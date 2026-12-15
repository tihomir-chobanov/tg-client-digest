package digest

import (
	"context"
	"fmt"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type Options struct {
	FolderName         string
	InitialMessagePool int
	StepDelay          time.Duration
	SummarizeDelay     time.Duration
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

	var batches []fetchedChatBatch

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
			report.Run.Status = domain.RunStatusFailed
			report.Run.ErrorMessage = err.Error()
			_ = s.repo.RecordDigestRun(ctx, report.Run)
			return report, fmt.Errorf("fetch folder activity %q: %w", s.opts.FolderName, err)
		}

		report.Run.ChatsChecked = len(rawBatches)
		batches = make([]fetchedChatBatch, 0, len(rawBatches))
		for _, item := range rawBatches {
			batches = append(batches, fetchedChatBatch{
				chat:      item.Chat,
				prevState: prevStatesByPeer[item.Chat.PeerID],
				msgs:      item.Messages,
			})
		}
	} else {
		chats, err := s.reader.ListFolderChats(ctx, s.opts.FolderName)
		if err != nil {
			report.Run.Status = domain.RunStatusFailed
			report.Run.ErrorMessage = err.Error()
			_ = s.repo.RecordDigestRun(ctx, report.Run)
			return nil, fmt.Errorf("list folder chats %q: %w", s.opts.FolderName, err)
		}

		report.Run.ChatsChecked = len(chats)
		batches = make([]fetchedChatBatch, 0, len(chats))

		for i, chat := range chats {
			if ctx.Err() != nil {
				report.Run.Status = domain.RunStatusPartialError
				report.Run.ErrorMessage = ctx.Err().Error()
				_ = s.repo.RecordDigestRun(ctx, report.Run)
				return report, ctx.Err()
			}

			if i > 0 {
				if err := sleepCtx(ctx, s.opts.StepDelay); err != nil {
					report.Run.Status = domain.RunStatusPartialError
					report.Run.ErrorMessage = err.Error()
					_ = s.repo.RecordDigestRun(ctx, report.Run)
					return report, err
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

			batches = append(batches, fetchedChatBatch{
				chat:      chat,
				prevState: prevState,
				msgs:      msgs,
			})
		}
	}

	for i, b := range batches {
		if ctx.Err() != nil {
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = ctx.Err().Error()
			_ = s.repo.RecordDigestRun(ctx, report.Run)
			return report, ctx.Err()
		}

		if i > 0 && len(b.msgs) > 0 && s.summarizer != nil {
			if err := sleepCtx(ctx, s.opts.SummarizeDelay); err != nil {
				report.Run.Status = domain.RunStatusPartialError
				report.Run.ErrorMessage = err.Error()
				_ = s.repo.RecordDigestRun(ctx, report.Run)
				return report, err
			}
		}
		s.applyChatBatch(ctx, employeeID, viewerEmployeeID, report, b)
	}

	if err := s.repo.RecordDigestRun(ctx, report.Run); err != nil {
		return report, fmt.Errorf("record digest run: %w", err)
	}

	return report, nil
}

func (s *Service) applyChatBatch(
	ctx context.Context,
	employeeID int64,
	viewerEmployeeID int64,
	report *domain.DigestReport,
	b fetchedChatBatch,
) {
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
		lastActive = &ts
		messageCopy := m
		latestMessage = &messageCopy
		if !m.Outgoing {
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
			return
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
		return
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
