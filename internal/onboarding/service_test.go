package onboarding

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestLogCommandOperationDurationIncludesCommandAndResultCount checks command timing log fields.
func TestLogCommandOperationDurationIncludesCommandAndResultCount(t *testing.T) {
	var output bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	defer slog.SetDefault(previousLogger)

	logCommandOperationDuration(
		context.Background(),
		123,
		"/no_reply",
		time.Now().Add(-2*time.Second),
		4,
		"completed",
	)

	for _, field := range []string{
		"bot command operation completed",
		"chat_id=123",
		"command=/no_reply",
		"duration=",
		"result_count=4",
		"outcome=completed",
	} {
		if !strings.Contains(output.String(), field) {
			t.Errorf("log output %q does not contain %q", output.String(), field)
		}
	}
}

// TestRunDigestsParallelUsesBoundedWorkersAndKeepsOrder checks concurrency limits and result ordering.
func TestRunDigestsParallelUsesBoundedWorkersAndKeepsOrder(t *testing.T) {
	employees := []domain.Employee{
		{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}, {ID: 5},
	}
	started := make(chan struct{}, len(employees))
	release := make(chan struct{})
	var running atomic.Int32
	var maxRunning atomic.Int32
	runner := func(_ context.Context, employee domain.Employee, _ int64) (*domain.DigestReport, error) {
		current := running.Add(1)
		for maximum := maxRunning.Load(); current > maximum; maximum = maxRunning.Load() {
			if maxRunning.CompareAndSwap(maximum, current) {
				break
			}
		}
		started <- struct{}{}
		<-release
		running.Add(-1)
		return &domain.DigestReport{EmployeeID: employee.ID}, nil
	}
	service := New(nil, nil, 0, "", "sessions", runner, nil)
	done := make(chan []domain.DigestReport, 1)
	go func() {
		done <- service.runDigestsParallel(context.Background(), employees, 99, "test")
	}()

	for i := 0; i < digestWorkers; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("parallel digest workers did not start")
		}
	}
	close(release)

	var reports []domain.DigestReport
	select {
	case reports = <-done:
	case <-time.After(time.Second):
		t.Fatal("parallel digest runs did not finish")
	}
	if got := maxRunning.Load(); got != digestWorkers {
		t.Fatalf("maximum concurrent runs = %d, want %d", got, digestWorkers)
	}
	if len(reports) != len(employees) {
		t.Fatalf("got %d reports, want %d", len(reports), len(employees))
	}
	for i, report := range reports {
		if report.EmployeeID != employees[i].ID {
			t.Fatalf("report %d has employee ID %d, want %d", i, report.EmployeeID, employees[i].ID)
		}
	}
}

// TestReserveDigestRunsPreventsConcurrentRuns verifies that one digest run is
// not started twice for the same employee at the same time.
func TestReserveDigestRunsPreventsConcurrentRuns(t *testing.T) {
	service := New(nil, nil, 0, "", "sessions", nil, nil)
	employees := []domain.Employee{
		{ID: 1, Role: domain.RoleEmployee},
		{ID: 2, Role: domain.RoleEmployee},
	}

	if !service.reserveDigestRuns(employees) {
		t.Fatal("first reservation unexpectedly failed")
	}
	if service.reserveDigestRuns([]domain.Employee{{ID: 1}}) {
		t.Fatal("second reservation reused a running employee")
	}

	service.releaseDigestRuns(employees)
	if !service.reserveDigestRuns([]domain.Employee{{ID: 2}}) {
		t.Fatal("reservation remained blocked after release")
	}
}

// TestTelegramFullName verifies display-name construction and username fallback.
func TestTelegramFullName(t *testing.T) {
	tests := []struct {
		user *botapi.User
		want string
	}{
		{user: &botapi.User{FirstName: "UniQ", LastName: "координация"}, want: "UniQ координация"},
		{user: &botapi.User{Username: "uniqcoor"}, want: "uniqcoor"},
		{user: nil, want: ""},
	}
	for _, tt := range tests {
		if got := telegramFullName(tt.user); got != tt.want {
			t.Fatalf("telegramFullName(%+v) = %q, want %q", tt.user, got, tt.want)
		}
	}
}

// TestSplitCommand verifies Telegram command parsing with and without arguments.
func TestSplitCommand(t *testing.T) {
	tests := []struct {
		input string
		cmd   string
		args  string
	}{
		{input: "/report", cmd: "/report", args: ""},
		{input: "/no_reply", cmd: "/no_reply", args: ""},
		{input: "/no_reply@uniq_bot", cmd: "/no_reply", args: ""},
		{input: "/employees", cmd: "/employees", args: ""},
		{input: "/invite Иван Петров | Clients", cmd: "/invite", args: "Иван Петров | Clients"},
	}
	for _, tt := range tests {
		cmd, args := splitCommand(tt.input)
		if cmd != tt.cmd || args != tt.args {
			t.Fatalf("splitCommand(%q) = (%q, %q), want (%q, %q)", tt.input, cmd, args, tt.cmd, tt.args)
		}
	}
}

// TestFormatEmployeesList verifies the employee count and HTML-safe names.
func TestFormatEmployeesList(t *testing.T) {
	employees := []domain.Employee{
		{ID: 1, FullName: "Иван Петров"},
		{ID: 2, FullName: "<Мария>"},
	}

	got := formatEmployeesList(employees)
	if !strings.Contains(got, "<b>2</b>") {
		t.Fatalf("employee count missing from %q", got)
	}
	if !strings.Contains(got, "Иван Петров") || !strings.Contains(got, "&lt;Мария&gt;") {
		t.Fatalf("employee names missing or unsafe in %q", got)
	}

	if got := formatEmployeesList(nil); got != "👥 <b>Активные сотрудники:</b> <b>0</b>\nСписок пуст." {
		t.Fatalf("empty employee list = %q", got)
	}
}

// TestFormatWaitingUsChats verifies waiting-chat labels, duration, and empty results.
func TestFormatWaitingUsChats(t *testing.T) {
	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
	chats := []domain.WaitingUsChat{{
		EmployeeName: "UniQ",
		ChatTitle:    "Виктория",
		WaitingSince: time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC),
	}}

	got := formatWaitingUsChats(chats, now)
	if !strings.Contains(got, "Виктория") || !strings.Contains(got, "UniQ") || !strings.Contains(got, "1 ч") ||
		!strings.Contains(got, "Клиент ждёт ответа") {
		t.Fatalf("formatWaitingUsChats() = %q", got)
	}

	if got := formatWaitingUsChats(nil, now); !strings.Contains(got, "нет чатов") {
		t.Fatalf("empty waiting-us result = %q", got)
	}
}

// TestParseInviteArgs verifies invite name and optional folder parsing.
func TestParseInviteArgs(t *testing.T) {
	name, folder := parseInviteArgs("Иван Петров | Sales")
	if name != "Иван Петров" || folder != "Sales" {
		t.Fatalf("got name=%q folder=%q", name, folder)
	}

	name, folder = parseInviteArgs("Иван Петров")
	if name != "Иван Петров" || folder != "Clients" {
		t.Fatalf("default folder got name=%q folder=%q", name, folder)
	}
}
