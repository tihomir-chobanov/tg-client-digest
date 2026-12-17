package migrations

import (
	"strings"
	"testing"
)

// TestDigestViewerMigration verifies that the migration adds the viewer/source
// cursor keys and provides a rollback that removes the viewer column.
func TestDigestViewerMigration(t *testing.T) {
	up, err := UpFS.ReadFile("000004_add_digest_viewers.up.sql")
	if err != nil {
		t.Fatalf("read viewer migration: %v", err)
	}

	sql := strings.ToLower(string(up))
	for _, required := range []string{"viewer_employee_id", "primary key", "employee_id", "peer_id"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("viewer migration missing %q", required)
		}
	}

	down, err := UpFS.ReadFile("000004_add_digest_viewers.down.sql")
	if err != nil {
		t.Fatalf("read migration rollback: %v", err)
	}
	if !strings.Contains(strings.ToLower(string(down)), "drop column if exists viewer_employee_id") {
		t.Fatal("viewer migration rollback does not remove viewer_employee_id")
	}
}

// TestPeerTypeChatKeyMigration verifies peer type is included in the key and rollback.
func TestPeerTypeChatKeyMigration(t *testing.T) {
	up, err := UpFS.ReadFile("000006_include_peer_type_in_chat_keys.up.sql")
	if err != nil {
		t.Fatalf("read peer type migration: %v", err)
	}
	sql := strings.ToLower(string(up))
	if !strings.Contains(sql, "primary key (viewer_employee_id, employee_id, peer_type, peer_id)") {
		t.Fatalf("peer type migration does not include peer_type in primary key: %s", sql)
	}

	down, err := UpFS.ReadFile("000006_include_peer_type_in_chat_keys.down.sql")
	if err != nil {
		t.Fatalf("read peer type rollback: %v", err)
	}
	if !strings.Contains(strings.ToLower(string(down)), "primary key (viewer_employee_id, employee_id, peer_id)") {
		t.Fatalf("peer type rollback does not restore previous key: %s", down)
	}
}
