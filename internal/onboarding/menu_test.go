package onboarding

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestCommandMenuMatchesTelegramLimits checks Bot API constraints for every role menu.
func TestCommandMenuMatchesTelegramLimits(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	for _, role := range []domain.Role{domain.RoleManager, domain.RoleEmployee, ""} {
		menu := commandMenu(role)
		if len(menu) == 0 {
			t.Fatalf("role %q: empty menu", role)
		}
		for _, c := range menu {
			if !valid.MatchString(c.Command) {
				t.Errorf("role %q: invalid command name %q", role, c.Command)
			}
			if n := utf8.RuneCountInString(c.Description); n < 1 || n > 256 {
				t.Errorf("role %q: command %q description length %d", role, c.Command, n)
			}
		}
	}
}

// TestCommandMenuMatchesHelp keeps the "/" menu and the /help text in sync per role.
func TestCommandMenuMatchesHelp(t *testing.T) {
	tests := []struct {
		role domain.Role
		help string
	}{
		{role: domain.RoleManager, help: msgManagerHelp},
		{role: domain.RoleEmployee, help: msgEmployeeHelp},
	}
	for _, tt := range tests {
		for _, c := range commandMenu(tt.role) {
			if !strings.Contains(tt.help, "/"+c.Command+" ") {
				t.Errorf("role %q: /%s is in the menu but not in /help", tt.role, c.Command)
			}
		}
	}
}

// TestEmployeeMenuHidesManagerCommands ensures employees are not offered manager-only commands.
func TestEmployeeMenuHidesManagerCommands(t *testing.T) {
	for _, c := range commandMenu(domain.RoleEmployee) {
		switch c.Command {
		case "report", "employees", "invite":
			t.Errorf("employee menu contains manager-only /%s", c.Command)
		}
	}
}

// TestUserTextsDoNotMentionRemovedCommands guards against stale command names after the rename.
func TestUserTextsDoNotMentionRemovedCommands(t *testing.T) {
	texts := []string{msgSuccess, msgEmployeeHelp, msgManagerHelp, msgUnknown, msgNotRegistered, msgUnregisteredHelp}
	for _, text := range texts {
		for _, old := range []string{"/check", "/go "} {
			if strings.Contains(text+" ", old) {
				t.Errorf("text %q still mentions %s", text, old)
			}
		}
	}
}
