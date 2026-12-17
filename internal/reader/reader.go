package reader

import (
	"context"
	"strings"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/digest"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

// RunEmployee authenticates an employee's Telegram account and runs their digest.
func RunEmployee(
	ctx context.Context,
	cfg *config.Config,
	repo domain.StateRepository,
	summarizer domain.Summarizer,
	emp domain.Employee,
	viewerEmployeeIDs ...int64,
) (*domain.DigestReport, error) {
	folderName, sessionPath := resolveDigestPaths(cfg, emp)

	client := tgclient.New(cfg.TGAPIID, cfg.TGAPIHash, cfg.TGPhone, sessionPath)
	service := digest.NewService(client, repo, summarizer, digest.Options{
		FolderName:           folderName,
		InitialMessagePool:   10,
		StepDelay:            time.Duration(cfg.TGStepDelayMs) * time.Millisecond,
		SummarizeDelay:       time.Duration(cfg.LLMRequestDelayMs) * time.Millisecond,
		SummarizeConcurrency: cfg.LLMConcurrency,
	})

	viewerEmployeeID := emp.ID
	if len(viewerEmployeeIDs) > 0 && viewerEmployeeIDs[0] != 0 {
		viewerEmployeeID = viewerEmployeeIDs[0]
	}
	report, err := service.RunFor(ctx, emp.ID, viewerEmployeeID)
	if report != nil {
		report.EmployeeID = emp.ID
		report.EmployeeName = emp.FullName
	}
	return report, err
}

// resolveDigestPaths chooses an employee-specific folder/session when set,
// otherwise falling back to the global configuration values.
func resolveDigestPaths(cfg *config.Config, emp domain.Employee) (folderName, sessionPath string) {
	folderName = strings.TrimSpace(emp.FolderName)
	if folderName == "" {
		folderName = cfg.TGFolderName
	}

	sessionPath = strings.TrimSpace(emp.SessionPath)
	if sessionPath == "" {
		sessionPath = cfg.TGSession
	}
	return folderName, sessionPath
}
