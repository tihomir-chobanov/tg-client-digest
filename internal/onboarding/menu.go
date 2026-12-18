package onboarding

import (
	"context"
	"log/slog"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

const menuSyncTimeout = 2 * time.Minute

// commandMenu returns the Telegram "/" menu for a role; unknown or empty roles get the guest menu.
func commandMenu(role domain.Role) []botapi.BotCommand {
	switch role {
	case domain.RoleManager:
		return []botapi.BotCommand{
			{Command: "no_reply", Description: descNoReplyManager},
			{Command: "report", Description: descReport},
			{Command: "employees", Description: descEmployees},
			{Command: "invite", Description: descInvite},
			{Command: "help", Description: descHelp},
		}
	case domain.RoleEmployee:
		return []botapi.BotCommand{
			{Command: "no_reply", Description: descNoReplyEmployee},
			{Command: "help", Description: descHelp},
		}
	default:
		return []botapi.BotCommand{
			{Command: "help", Description: descHelp},
			{Command: "cancel", Description: descCancel},
		}
	}
}

// syncCommandMenus sets the guest menu as default and a role menu for every active employee chat.
// Failures are logged only: the menu is a convenience, commands work without it.
func (s *Service) syncCommandMenus(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, menuSyncTimeout)
	defer cancel()

	if err := s.bot.SetMyCommands(ctx, commandMenu(""), botapi.ScopeDefault()); err != nil {
		slog.ErrorContext(ctx, "failed to set default command menu", "error", err)
	}

	employees, err := s.store.ListActiveEmployees(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to list employees for command menus", "error", err)
		return
	}
	for _, employee := range employees {
		if employee.TGChatID == nil {
			continue
		}
		s.setChatMenu(ctx, *employee.TGChatID, employee.Role)
	}
}

// setChatMenu sets the role menu for one private chat.
func (s *Service) setChatMenu(ctx context.Context, chatID int64, role domain.Role) {
	if err := s.bot.SetMyCommands(ctx, commandMenu(role), botapi.ScopeChat(chatID)); err != nil {
		slog.ErrorContext(ctx, "failed to set chat command menu", "chat_id", chatID, "role", role, "error", err)
	}
}
