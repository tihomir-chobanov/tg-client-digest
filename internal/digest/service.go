package digest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type Options struct {
	FolderName         string
	InitialMessagePool int
	StepDelay          time.Duration
	SummarizeDelay     time.Duration
	// MaxSummariesPerRun caps LLM calls in one run (0 = unlimited).
	// Chats beyond the cap keep their cursor and are handled by the next run.
	MaxSummariesPerRun int
}

type fetchedChatBatch struct {
	chat      domain.FolderChat
	prevState *domain.ChatState
	msgs      []domain.Message
}

type Service struct {
	reader     domain.ChatReader
	repo       domain.StateRepository
	summarizer domain.Summarizer // optional; nil skips LLM step
	opts       Options
}

func NewService(
	reader domain.ChatReader,
	repo domain.StateRepository,
	summarizer domain.Summarizer,
	opts Options,
) *Service {
	if opts.FolderName == "" {
		opts.FolderName = "Clients"
	}
	if opts.InitialMessagePool <= 0 {
		opts.InitialMessagePool = 20
	}
	if opts.StepDelay <= 0 {
		opts.StepDelay = 150 * time.Millisecond
	}
	if opts.SummarizeDelay <= 0 {
		opts.SummarizeDelay = time.Second
	}

	return &Service{
		reader:     reader,
		repo:       repo,
		summarizer: summarizer,
		opts:       opts,
	}
}

// Run executes one incremental digest pass across all chats in the configured folder for a given employee.
func (s *Service) Run(ctx context.Context, employeeID int64) (*domain.DigestReport, error) {
	return s.RunFor(ctx, employeeID, employeeID)
}

// RunFor executes a digest for one employee account as viewed by viewerEmployeeID.
// Read cursors are isolated per viewer so an employee and a manager do not consume
// the same new-message state from each other's /go requests.
func (s *Service) RunFor(ctx context.Context, employeeID, viewerEmployeeID int64) (*domain.DigestReport, error) {
	report := &domain.DigestReport{
		EmployeeID: employeeID,
		FolderName: s.opts.FolderName,
		Run: domain.DigestRun{
			EmployeeID: employeeID,
			FolderName: s.opts.FolderName,
			Status:     domain.RunStatusSuccess,
		},
	}

	batches, err := s.collectBatches(ctx, employeeID, viewerEmployeeID, report)
	if err != nil {
		return report, err
	}

	// Newest conversations first: if the run is cut short (quota or cap),
	// the most recent activity is the part that got summarized.
	sort.SliceStable(batches, func(i, j int) bool {
		return lastMessageTime(batches[i]).After(lastMessageTime(batches[j]))
	})

	for i, b := range batches {
		if ctx.Err() != nil {
			s.failRun(ctx, report, domain.RunStatusPartialError, ctx.Err())
			return report, ctx.Err()
		}

		if s.summarizer != nil {
			if limit := s.opts.MaxSummariesPerRun; limit > 0 && i >= limit {
				report.Run.Status = domain.RunStatusPartialError
				report.Run.ErrorMessage = fmt.Sprintf(
					"summary limit per run reached: %d chats left for the next run", len(batches)-i,
				)
				break
			}
			if i > 0 {
				if err := sleepCtx(ctx, s.opts.SummarizeDelay); err != nil {
					s.failRun(ctx, report, domain.RunStatusPartialError, err)
					return report, err
				}
			}
		}

		err := s.applyChatBatch(ctx, employeeID, viewerEmployeeID, report, b)
		if errors.Is(err, domain.ErrLLMQuotaExceeded) {
			// No point in hammering the provider for the remaining chats.
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = fmt.Sprintf(
				"LLM daily quota exhausted: %d chats left for the next run", len(batches)-i,
			)
			break
		}
	}

	if err := s.recordRun(ctx, report.Run); err != nil {
		return report, fmt.Errorf("record digest run: %w", err)
	}

	return report, nil
}

// collectBatches reads new messages for every chat in the folder.
func (s *Service) collectBatches(
	ctx context.Context,
	employeeID, viewerEmployeeID int64,
	report *domain.DigestReport,
) ([]fetchedChatBatch, error) {
	if batchReader, ok := s.reader.(domain.BatchChatReader); ok {
		prevStatesByPeer := make(map[int64]*domain.ChatState)

		rawBatches, err := batchReader.FetchFolderActivity(
			ctx,
			s.opts.FolderName,
			s.opts.InitialMessagePool,
			s.opts.StepDelay,
			func(ctx context.Context, chat domain.FolderChat) (int, error) {
				prevState, stateErr := s.repo.GetChatState(ctx, viewerEmployeeID, employeeID, chat.PeerID)
				if stateErr != nil {
					return 0, stateErr
				}
				prevStatesByPeer[chat.PeerID] = prevState
				if prevState != nil {
					return prevState.LastMsgID, nil
				}
				return 0, nil
			},
		)
		if err != nil {
			s.failRun(ctx, report, domain.RunStatusFailed, err)
			return nil, fmt.Errorf("fetch folder activity %q: %w", s.opts.FolderName, err)
		}

		report.Run.ChatsChecked = len(rawBatches)
		batches := make([]fetchedChatBatch, 0, len(rawBatches))
		for _, item := range rawBatches {
			if len(item.Messages) == 0 {
				continue
			}
			batches = append(batches, fetchedChatBatch{
				chat:      item.Chat,
				prevState: prevStatesByPeer[item.Chat.PeerID],
				msgs:      item.Messages,
			})
		}
		return batches, nil
	}

	// Fallback for readers without batch support.
	chats, err := s.reader.ListFolderChats(ctx, s.opts.FolderName)
	if err != nil {
		s.failRun(ctx, report, domain.RunStatusFailed, err)
		return nil, fmt.Errorf("list folder chats %q: %w", s.opts.FolderName, err)
	}

	report.Run.ChatsChecked = len(chats)
	batches := make([]fetchedChatBatch, 0, len(chats))

	for i, chat := range chats {
		if ctx.Err() != nil {
			s.failRun(ctx, report, domain.RunStatusPartialError, ctx.Err())
			return nil, ctx.Err()
		}

		if i > 0 {
			if err := sleepCtx(ctx, s.opts.StepDelay); err != nil {
				s.failRun(ctx, report, domain.RunStatusPartialError, err)
				return nil, err
			}
		}

		prevState, err := s.repo.GetChatState(ctx, viewerEmployeeID, employeeID, chat.PeerID)
		if err != nil {
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = fmt.Sprintf("chat %d (%s): %v", chat.PeerID, chat.Title, err)
			continue
		}

		afterMsgID := 0
		if prevState != nil {
			afterMsgID = prevState.LastMsgID
		}

		msgs, err := s.reader.FetchNewMessages(ctx, chat, afterMsgID, s.opts.InitialMessagePool)
		if err != nil {
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = fmt.Sprintf("fetch messages chat %d (%s): %v", chat.PeerID, chat.Title, err)
			continue
		}
		if len(msgs) == 0 {
			continue
		}

		batches = append(batches, fetchedChatBatch{
			chat:      chat,
			prevState: prevState,
			msgs:      msgs,
		})
	}
	return batches, nil
}

// applyChatBatch summarizes one chat and persists its state.
// It returns an error only when the LLM step failed, so the caller can react to quota errors.
func (s *Service) applyChatBatch(
	ctx context.Context,
	employeeID int64,
	viewerEmployeeID int64,
	report *domain.DigestReport,
	b fetchedChatBatch,
) error {
	afterMsgID := 0
	maxMsgID := 0
	var lastActive *time.Time
	var latestIncoming *time.Time
	var latestMessage *domain.Message
	stage := domain.StageNew
	summary := ""
	waitingUsSince := (*time.Time)(nil)

	if b.prevState != nil {
		afterMsgID = b.prevState.LastMsgID
		maxMsgID = b.prevState.LastMsgID
		lastActive = b.prevState.LastActivityAt
		if b.prevState.Stage != "" {
			stage = b.prevState.Stage
		}
		summary = b.prevState.LastSummary
		waitingUsSince = b.prevState.WaitingUsSince
	}

	for _, m := range b.msgs {
		if m.ID > maxMsgID {
			maxMsgID = m.ID
		}
		ts := m.Timestamp
		// Keep the latest timestamp regardless of the order messages arrive in.
		if lastActive == nil || ts.After(*lastActive) {
			lastActive = &ts
		}
		messageCopy := m
		if latestMessage == nil || m.Timestamp.After(latestMessage.Timestamp) || m.ID > latestMessage.ID {
			latestMessage = &messageCopy
		}
		if !m.Outgoing && (latestIncoming == nil || ts.After(*latestIncoming)) {
			latestIncoming = &ts
		}
	}
	if maxMsgID < afterMsgID {
		maxMsgID = afterMsgID
	}

	if len(b.msgs) > 0 && s.summarizer != nil {
		res, sumErr := s.summarizer.SummarizeChat(ctx, b.chat, b.prevState, b.msgs)
		if sumErr != nil {
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = fmt.Sprintf("summarize chat %d (%s): %v", b.chat.PeerID, b.chat.Title, sumErr)
			// Do not advance last_msg_id: these messages must be summarized on the next run.
			return sumErr
		}

		if res.Stage != "" {
			stage = res.Stage
		}
		if res.Summary != "" {
			summary = res.Summary
		}
		if latestMessage != nil && latestMessage.Outgoing {
			waitingUsSince = nil
			if res.Stage == domain.StageWaitingUs {
				stage = domain.StageWaitingClient
			}
		} else if res.Stage == domain.StageWaitingUs {
			if latestIncoming != nil {
				waitingUsSince = latestIncoming
			} else if waitingUsSince == nil {
				waitingUsSince = lastActive
			}
		} else {
			waitingUsSince = nil
		}
	}

	nextState := domain.ChatState{
		ViewerEmployeeID: viewerEmployeeID,
		EmployeeID:       employeeID,
		PeerID:           b.chat.PeerID,
		PeerType:         b.chat.PeerType,
		Title:            b.chat.Title,
		LastMsgID:        maxMsgID,
		Stage:            stage,
		LastSummary:      summary,
		LastActivityAt:   lastActive,
		WaitingUsSince:   waitingUsSince,
	}

	if err := s.repo.UpsertChatState(ctx, nextState); err != nil {
		report.Run.Status = domain.RunStatusPartialError
		report.Run.ErrorMessage = fmt.Sprintf("upsert state chat %d (%s): %v", b.chat.PeerID, b.chat.Title, err)
		return nil
	}

	if len(b.msgs) > 0 {
		report.Run.ChatsWithNewMsgs++
		report.Items = append(report.Items, domain.ChatDigestItem{
			Chat:       b.chat,
			NewCount:   len(b.msgs),
			MaxMsgID:   maxMsgID,
			Stage:      stage,
			Summary:    summary,
			LastActive: lastActive,
		})
	}
	return nil
}

// failRun marks the run as failed/partial and persists it.
func (s *Service) failRun(ctx context.Context, report *domain.DigestReport, status domain.RunStatus, cause error) {
	report.Run.Status = status
	report.Run.ErrorMessage = cause.Error()
	_ = s.recordRun(ctx, report.Run)
}

// recordRun persists the run even when ctx is already cancelled,
// because a cancelled run is exactly the one worth recording.
func (s *Service) recordRun(ctx context.Context, run domain.DigestRun) error {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.repo.RecordDigestRun(saveCtx, run)
}

func lastMessageTime(b fetchedChatBatch) time.Time {
	var latest time.Time
	for _, m := range b.msgs {
		if m.Timestamp.After(latest) {
			latest = m.Timestamp
		}
	}
	return latest
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}