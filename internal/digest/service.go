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
	if opts.InitialMessagePool <= 0 {
		opts.InitialMessagePool = 20
	}
	if opts.StepDelay <= 0 {
		opts.StepDelay = 150 * time.Millisecond
	}

	return &Service{
		reader:     reader,
		repo:       repo,
		summarizer: summarizer,
		opts:       opts,
	}
}

// Run executes one incremental digest pass across all chats in the configured folder.
func (s *Service) Run(ctx context.Context) (*domain.DigestReport, error) {
	report := &domain.DigestReport{
		FolderName: s.opts.FolderName,
		Run: domain.DigestRun{
			FolderName: s.opts.FolderName,
			Status:     domain.RunStatusSuccess,
		},
	}

	chats, err := s.reader.ListFolderChats(ctx, s.opts.FolderName)
	if err != nil {
		report.Run.Status = domain.RunStatusFailed
		report.Run.ErrorMessage = err.Error()
		_ = s.repo.RecordDigestRun(ctx, report.Run)
		return nil, fmt.Errorf("list folder chats %q: %w", s.opts.FolderName, err)
	}

	report.Run.ChatsChecked = len(chats)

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

		prevState, err := s.repo.GetChatState(ctx, chat.PeerID)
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

		maxMsgID := afterMsgID
		var lastActive *time.Time
		if prevState != nil {
			lastActive = prevState.LastActivityAt
		}

		for _, m := range msgs {
			if m.ID > maxMsgID {
				maxMsgID = m.ID
			}
			ts := m.Timestamp
			lastActive = &ts
		}

		stage := domain.StageNew
		summary := ""
		if prevState != nil {
			if prevState.Stage != "" {
				stage = prevState.Stage
			}
			summary = prevState.LastSummary
		}

		if len(msgs) > 0 && s.summarizer != nil {
			res, sumErr := s.summarizer.SummarizeChat(ctx, chat, prevState, msgs)
			if sumErr != nil {
				report.Run.Status = domain.RunStatusPartialError
				report.Run.ErrorMessage = fmt.Sprintf("summarize chat %d (%s): %v", chat.PeerID, chat.Title, sumErr)
			} else {
				if res.Stage != "" {
					stage = res.Stage
				}
				if res.Summary != "" {
					summary = res.Summary
				}
			}
		}

		nextState := domain.ChatState{
			PeerID:         chat.PeerID,
			PeerType:       chat.PeerType,
			Title:          chat.Title,
			LastMsgID:      maxMsgID,
			Stage:          stage,
			LastSummary:    summary,
			LastActivityAt: lastActive,
		}

		if err := s.repo.UpsertChatState(ctx, nextState); err != nil {
			report.Run.Status = domain.RunStatusPartialError
			report.Run.ErrorMessage = fmt.Sprintf("upsert state chat %d (%s): %v", chat.PeerID, chat.Title, err)
			continue
		}

		if len(msgs) > 0 {
			report.Run.ChatsWithNewMsgs++
			report.Items = append(report.Items, domain.ChatDigestItem{
				Chat:       chat,
				NewCount:   len(msgs),
				MaxMsgID:   maxMsgID,
				Stage:      stage,
				Summary:    summary,
				LastActive: lastActive,
			})
		}
	}

	if err := s.repo.RecordDigestRun(ctx, report.Run); err != nil {
		return report, fmt.Errorf("record digest run: %w", err)
	}

	return report, nil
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