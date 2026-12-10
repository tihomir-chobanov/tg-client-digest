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

func RunEmployee(
	ctx context.Context,
	cfg *config.Config,
	repo domain.StateRepository,
	summarizer domain.Summarizer,
	emp domain.Employee,
) (*domain.DigestReport, error) {
	folderName := strings.TrimSpace(emp.FolderName)
	if folderName == "" {
		folderName = cfg.TGFolderName
	}

	sessionPath := strings.TrimSpace(emp.SessionPath)
	if sessionPath == "" {
		sessionPath = cfg.TGSession
	}

	client := tgclient.New(cfg.TGAPIID, cfg.TGAPIHash, cfg.TGPhone, sessionPath)
	service := digest.NewService(client, repo, summarizer, digest.Options{
		FolderName:         folderName,
		InitialMessagePool: 10,
		StepDelay:          150 * time.Millisecond,
	})

	report, err := service.Run(ctx, emp.ID)
	if report != nil {
		report.EmployeeID = emp.ID
		report.EmployeeName = emp.FullName
	}
	return report, err
}
