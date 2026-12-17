package digest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type testBatchReader struct {
	chat         domain.FolderChat
	afterByKey   map[string]int
	messages     []domain.Message
	requestedIDs []int
	err          error
}

func (r *testBatchReader) FetchFolderActivity(
	ctx context.Context,
	folderName string,
	initialLimit int,
	stepDelay time.Duration,
	afterMsgIDForChat func(context.Context, domain.FolderChat) (int, error),
) ([]domain.FolderChatMessages, error) {
	if r.err != nil {
		return nil, r.err
	}
	after, err := afterMsgIDForChat(ctx, r.chat)
	if err != nil {
		return nil, err
	}
	r.requestedIDs = append(r.requestedIDs, after)
	return []domain.FolderChatMessages{{Chat: r.chat, Messages: r.messages}}, nil
}

func (r *testBatchReader) ListFolderChats(ctx context.Context, folderName string) ([]domain.FolderChat, error) {
	return []domain.FolderChat{r.chat}, nil
}

func (r *testBatchReader) FetchNewMessages(
	ctx context.Context,
	chat domain.FolderChat,
	afterMsgID int,
	initialLimit int,
) ([]domain.Message, error) {
	r.requestedIDs = append(r.requestedIDs, afterMsgID)
	return r.messages, nil
}

type testStateRepo struct {
	states         map[string]*domain.ChatState
	upserts        []domain.ChatState
	titleUpdates   []domain.ChatState
	digestRuns     []domain.DigestRun
	getErr         error
	upsertErr      error
	updateTitleErr error
}

func stateKey(viewerEmployeeID, employeeID, peerID int64) string {
	return fmt.Sprintf("%d:%d:%d", viewerEmployeeID, employeeID, peerID)
}

func (r *testStateRepo) GetChatState(ctx context.Context, viewerEmployeeID, employeeID, peerID int64) (*domain.ChatState, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	if state := r.states[stateKey(viewerEmployeeID, employeeID, peerID)]; state != nil {
		copy := *state
		return &copy, nil
	}
	return nil, nil
}

func (r *testStateRepo) UpsertChatState(ctx context.Context, state domain.ChatState) error {
	if r.upsertErr != nil {
		return r.upsertErr
	}
	r.upserts = append(r.upserts, state)
	r.states[stateKey(state.ViewerEmployeeID, state.EmployeeID, state.PeerID)] = &state
	return nil
}

func (r *testStateRepo) UpdateChatTitle(ctx context.Context, viewerEmployeeID, employeeID, peerID int64, title string) error {
	if r.updateTitleErr != nil {
		return r.updateTitleErr
	}
	key := stateKey(viewerEmployeeID, employeeID, peerID)
	state := *r.states[key]
	state.Title = title
	r.states[key] = &state
	r.titleUpdates = append(r.titleUpdates, state)
	return nil
}

func (r *testStateRepo) RecordDigestRun(ctx context.Context, run domain.DigestRun) error {
	r.digestRuns = append(r.digestRuns, run)
	return nil
}

type testSummarizer struct {
	result domain.ChatSummaryResult
	err    error
	calls  int
}

// SummarizeChat provides a deterministic summarizer implementation for digest tests.
func (s *testSummarizer) SummarizeChat(
	ctx context.Context,
	chat domain.FolderChat,
	previousState *domain.ChatState,
	messages []domain.Message,
) (domain.ChatSummaryResult, error) {
	s.calls++
	return s.result, s.err
}

// TestRunForKeepsMessageCursorsSeparatePerViewer verifies that employee and manager
// viewers maintain independent last-message cursors for the same source employee.
func TestRunForKeepsMessageCursorsSeparatePerViewer(t *testing.T) {
	chat := domain.FolderChat{PeerID: 100, PeerType: domain.PeerTypeUser, Title: "Client"}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	repo.states[stateKey(20, 10, chat.PeerID)] = &domain.ChatState{
		ViewerEmployeeID: 20,
		EmployeeID:       10,
		PeerID:           chat.PeerID,
		LastMsgID:        120,
		Stage:            domain.StageWaitingUs,
	}
	repo.states[stateKey(30, 10, chat.PeerID)] = &domain.ChatState{
		ViewerEmployeeID: 30,
		EmployeeID:       10,
		PeerID:           chat.PeerID,
		LastMsgID:        100,
		Stage:            domain.StageWaitingClient,
	}

	reader := &testBatchReader{
		chat: chat,
		messages: []domain.Message{{
			ID:        121,
			Text:      "new message",
			Timestamp: time.Unix(1700000000, 0).UTC(),
		}},
	}
	service := NewService(reader, repo, nil, Options{FolderName: "Clients", InitialMessagePool: 10})

	report, err := service.RunFor(context.Background(), 10, 20)
	if err != nil {
		t.Fatalf("RunFor: %v", err)
	}
	if len(reader.requestedIDs) != 1 || reader.requestedIDs[0] != 120 {
		t.Fatalf("first cursor requests = %v, want [120]", reader.requestedIDs)
	}
	if len(report.Items) != 1 {
		t.Fatalf("first report items = %d, want 1", len(report.Items))
	}

	reader.requestedIDs = nil
	_, err = service.RunFor(context.Background(), 10, 30)
	if err != nil {
		t.Fatalf("RunFor second viewer: %v", err)
	}
	if len(reader.requestedIDs) != 1 || reader.requestedIDs[0] != 100 {
		t.Fatalf("second cursor requests = %v, want [100]", reader.requestedIDs)
	}
	if len(repo.upserts) != 2 {
		t.Fatalf("upsert count = %d, want 2", len(repo.upserts))
	}
}

func TestEmptyBatchSkipsSummarizer(t *testing.T) {
	chat := domain.FolderChat{PeerID: 199, PeerType: domain.PeerTypeChat, Title: "Group"}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	reader := &testBatchReader{chat: chat, messages: nil}
	sum := &testSummarizer{}
	service := NewService(reader, repo, sum, Options{FolderName: "Clients"})

	report, err := service.Run(context.Background(), 10)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if sum.calls != 0 {
		t.Fatalf("summarizer calls = %d, want 0", sum.calls)
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("empty batch created %d upserts, want 0", len(repo.upserts))
	}
	if report.Run.ChatsChecked != 1 {
		t.Fatalf("ChatsChecked = %d, want 1", report.Run.ChatsChecked)
	}
}

func TestEmptyBatchRefreshesResolvedTitle(t *testing.T) {
	chat := domain.FolderChat{
		PeerID:        201,
		PeerType:      domain.PeerTypeChat,
		Title:         "Support Group",
		TitleResolved: true,
	}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	key := stateKey(10, 10, chat.PeerID)
	repo.states[key] = &domain.ChatState{
		ViewerEmployeeID: 10,
		EmployeeID:       10,
		PeerID:           chat.PeerID,
		PeerType:         domain.PeerTypeChat,
		Title:            "Chat 201",
		LastMsgID:        77,
		Stage:            domain.StageWaitingUs,
	}
	reader := &testBatchReader{chat: chat}
	service := NewService(reader, repo, nil, Options{FolderName: "Clients"})

	report, err := service.RunFor(context.Background(), 10, 10)
	if err != nil {
		t.Fatalf("RunFor: %v", err)
	}
	if got := repo.states[key].Title; got != chat.Title {
		t.Fatalf("stored title = %q, want %q", got, chat.Title)
	}
	if len(repo.titleUpdates) != 1 {
		t.Fatalf("title update count = %d, want 1", len(repo.titleUpdates))
	}
	if got := repo.states[key].LastMsgID; got != 77 {
		t.Fatalf("last message ID = %d, want unchanged cursor 77", got)
	}
	if report.Run.Status != domain.RunStatusSuccess {
		t.Fatalf("run status = %q, want success", report.Run.Status)
	}
}

func TestEmptyBatchDoesNotReplaceTitleWithFallback(t *testing.T) {
	chat := domain.FolderChat{
		PeerID:        202,
		PeerType:      domain.PeerTypeChat,
		Title:         "Chat 202",
		TitleResolved: false,
	}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	key := stateKey(10, 10, chat.PeerID)
	repo.states[key] = &domain.ChatState{
		ViewerEmployeeID: 10,
		EmployeeID:       10,
		PeerID:           chat.PeerID,
		PeerType:         domain.PeerTypeChat,
		Title:            "Known Group",
	}
	service := NewService(&testBatchReader{chat: chat}, repo, nil, Options{FolderName: "Clients"})

	if _, err := service.RunFor(context.Background(), 10, 10); err != nil {
		t.Fatalf("RunFor: %v", err)
	}
	if got := repo.states[key].Title; got != "Known Group" {
		t.Fatalf("stored title = %q, want existing title to remain", got)
	}
	if len(repo.titleUpdates) != 0 {
		t.Fatalf("title update count = %d, want 0", len(repo.titleUpdates))
	}
}

func TestBatchErrorReturnsPartialReport(t *testing.T) {
	reader := &testBatchReader{
		chat: domain.FolderChat{PeerID: 200, PeerType: domain.PeerTypeChat, Title: "Group"},
		err:  errors.New("missing access_hash"),
	}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	service := NewService(reader, repo, nil, Options{FolderName: "Clients"})

	report, err := service.Run(context.Background(), 10)
	if err == nil {
		t.Fatal("Run unexpectedly succeeded")
	}
	if report == nil {
		t.Fatal("Run returned nil report on batch error")
	}
	if report.Run.Status != domain.RunStatusFailed {
		t.Fatalf("Run status = %q, want failed", report.Run.Status)
	}
	if report.Run.ErrorMessage == "" {
		t.Fatal("Run error message is empty")
	}
}

func TestOutgoingLastMessageClearsWaitingUs(t *testing.T) {
	chat := domain.FolderChat{PeerID: 300, PeerType: domain.PeerTypeUser, Title: "Client"}
	repo := &testStateRepo{states: make(map[string]*domain.ChatState)}
	waitingSince := time.Unix(1700000000, 0).UTC()
	repo.states[stateKey(10, 10, chat.PeerID)] = &domain.ChatState{
		ViewerEmployeeID: 10,
		EmployeeID:       10,
		PeerID:           chat.PeerID,
		Stage:            domain.StageWaitingUs,
		WaitingUsSince:   &waitingSince,
	}
	reader := &testBatchReader{
		chat: chat,
		messages: []domain.Message{{
			ID:        51,
			Outgoing:  true,
			Text:      "Forwarded files",
			Timestamp: time.Unix(1700000200, 0).UTC(),
		}},
	}
	sum := &testSummarizer{result: domain.ChatSummaryResult{
		Stage:   domain.StageWaitingUs,
		Summary: "Forwarded documents",
	}}
	service := NewService(reader, repo, sum, Options{FolderName: "Clients"})

	_, err := service.Run(context.Background(), 10)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(repo.upserts) != 1 {
		t.Fatalf("upsert count = %d, want 1", len(repo.upserts))
	}
	state := repo.upserts[0]
	if state.Stage != domain.StageWaitingClient {
		t.Fatalf("stage = %q, want %q", state.Stage, domain.StageWaitingClient)
	}
	if state.WaitingUsSince != nil {
		t.Fatalf("waiting_since = %v, want nil after outgoing message", state.WaitingUsSince)
	}
}

// TestSummarizerFailureDoesNotAdvanceCursor verifies that LLM failures keep
// unprocessed messages pending so the same cursor can be summarized on the next run.
func TestSummarizerFailureDoesNotAdvanceCursor(t *testing.T) {
	chat := domain.FolderChat{PeerID: 200, PeerType: domain.PeerTypeChat, Title: "Group"}
	repo := &testStateRepo{
		states: map[string]*domain.ChatState{},
	}
	reader := &testBatchReader{
		chat: chat,
		messages: []domain.Message{{
			ID:        50,
			Text:      "cannot summarize yet",
			Timestamp: time.Unix(1700000100, 0).UTC(),
		}},
	}
	sum := &testSummarizer{err: errors.New("LLM unavailable")}
	service := NewService(reader, repo, sum, Options{FolderName: "Clients"})

	report, err := service.Run(context.Background(), 10)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("cursor advanced after summarizer failure: %+v", repo.upserts)
	}
	if len(report.Items) != 0 {
		t.Fatalf("failed summary produced %d items, want 0", len(report.Items))
	}
	if report.Run.Status != domain.RunStatusPartialError {
		t.Fatalf("status = %q, want %q", report.Run.Status, domain.RunStatusPartialError)
	}
}
