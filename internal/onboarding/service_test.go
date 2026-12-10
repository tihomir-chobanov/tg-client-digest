package onboarding

import (
	"testing"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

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
