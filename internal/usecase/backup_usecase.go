package usecase

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/byte4cat/ndo/internal/domain"
)

// BackupUsecase copies the database.
type BackupUsecase struct {
	backupper domain.Backupper
}

// NewBackupUsecase returns a BackupUsecase.
func NewBackupUsecase(backupper domain.Backupper) *BackupUsecase {
	return &BackupUsecase{backupper: backupper}
}

// Backup writes a consistent copy of the database to path, relative to dir,
// and returns the absolute path written. An existing file is never replaced.
func (u *BackupUsecase) Backup(ctx context.Context, dir, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%w: no backup file given", domain.ErrInvalidInput)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	if err := u.backupper.Backup(ctx, path); err != nil {
		return "", err
	}
	return path, nil
}
