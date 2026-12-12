package reader

import (
	"testing"

	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestResolveDigestPaths verifies employee overrides and global fallbacks.
func TestResolveDigestPaths(t *testing.T) {
	cfg := &config.Config{TGFolderName: "Global", TGSession: "global.json"}

	t.Run("uses employee values", func(t *testing.T) {
		folder, session := resolveDigestPaths(cfg, domain.Employee{
			FolderName:  "Clients",
			SessionPath: "employee.json",
		})
		if folder != "Clients" || session != "employee.json" {
			t.Fatalf("got folder=%q session=%q", folder, session)
		}
	})

	t.Run("uses global fallbacks", func(t *testing.T) {
		folder, session := resolveDigestPaths(cfg, domain.Employee{})
		if folder != "Global" || session != "global.json" {
			t.Fatalf("got folder=%q session=%q", folder, session)
		}
	})
}
