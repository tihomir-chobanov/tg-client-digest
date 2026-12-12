package notifier

import (
	"strings"
	"testing"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestFormatReportChunksNoNewMessages verifies the employee report shown when
// no chat has changed since the previous digest run.
func TestFormatReportChunksNoNewMessages(t *testing.T) {
	report := domain.DigestReport{
		FolderName: "Clients",
		Run: domain.DigestRun{
			ChatsChecked: 11,
			Status:       domain.RunStatusSuccess,
		},
	}

	chunks := formatReportChunks(report, maxTelegramMessageLen)
	if len(chunks) != 1 {
		t.Fatalf("chunk count = %d, want 1", len(chunks))
	}
	if !strings.Contains(chunks[0], "новых сообщений нет") {
		t.Fatalf("unexpected no-new-message text: %q", chunks[0])
	}
}

// TestFormatManagerChunksEscapesAndCounts verifies manager summary totals,
// HTML escaping, and inclusion of a newly active chat.
func TestFormatManagerChunksEscapesAndCounts(t *testing.T) {
	reports := []domain.DigestReport{{
		EmployeeName: "Карина",
		FolderName:   "Clients",
		Run: domain.DigestRun{
			ChatsChecked:     11,
			ChatsWithNewMsgs: 1,
			Status:           domain.RunStatusSuccess,
		},
		Items: []domain.ChatDigestItem{{
			Chat:     domain.FolderChat{Title: "Тихомир <script>"},
			NewCount: 4,
			Stage:    domain.StageClosed,
			Summary:  "Всё закрыто.",
		}},
	}}

	chunks := formatManagerChunks(reports, maxTelegramMessageLen)
	if len(chunks) != 1 {
		t.Fatalf("chunk count = %d, want 1", len(chunks))
	}
	if !strings.Contains(chunks[0], "Новых активностей: <b>1</b>") {
		t.Fatalf("missing manager activity count: %q", chunks[0])
	}
	if !strings.Contains(chunks[0], "Тихомир &lt;script&gt;") {
		t.Fatalf("chat title was not HTML-escaped: %q", chunks[0])
	}
}
