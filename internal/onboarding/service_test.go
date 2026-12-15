package onboarding

import (
	"strings"
	"testing"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestSelectDigestEmployees verifies that managers receive all reports while
// employees receive only their own report.
func TestSelectDigestEmployees(t *testing.T) {
	staff := domain.Employee{ID: 1, Role: domain.RoleEmployee}
	manager := domain.Employee{ID: 2, Role: domain.RoleManager}
	active := []domain.Employee{staff, manager}

	t.Run("manager receives all active employees", func(t *testing.T) {
		got := selectDigestEmployees(manager, active)
		if len(got) != len(active) {
			t.Fatalf("got %d employees, want %d", len(got), len(active))
		}
		for i := range active {
			if got[i].ID != active[i].ID {
				t.Fatalf("employee %d has ID %d, want %d", i, got[i].ID, active[i].ID)
			}
		}
	})

	t.Run("employee receives only their own report", func(t *testing.T) {
		got := selectDigestEmployees(staff, active)
		if len(got) != 1 || got[0].ID != staff.ID {
			t.Fatalf("got employees %#v, want only employee %d", got, staff.ID)
		}
	})

	t.Run("unknown role receives no reports", func(t *testing.T) {
		got := selectDigestEmployees(domain.Employee{ID: 3, Role: "unknown"}, active)
		if len(got) != 0 {
			t.Fatalf("got %d employees, want none", len(got))
		}
	})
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
		{input: "/go", cmd: "/go", args: ""},
		{input: "/check", cmd: "/check", args: ""},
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

func TestFormatWaitingUsChats(t *testing.T) {
	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
	chats := []domain.WaitingUsChat{{
		EmployeeName: "UniQ",
		ChatTitle:    "Виктория",
		WaitingSince: time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC),
	}}

	got := formatWaitingUsChats(chats, now)
	if !strings.Contains(got, "Виктория") || !strings.Contains(got, "UniQ") || !strings.Contains(got, "1 ч") {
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
