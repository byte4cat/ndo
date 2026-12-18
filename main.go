// Command ndo is a to-do list shared by people and coding agents.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/byte4cat/ndo/cmd"
	"github.com/byte4cat/ndo/internal/config"
	"github.com/byte4cat/ndo/internal/editor"
	"github.com/byte4cat/ndo/internal/gitrepo"
	"github.com/byte4cat/ndo/internal/repository"
	"github.com/byte4cat/ndo/internal/usecase"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cmd.Run(ctx, os.Args[1:], cmd.Deps{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Getenv: os.Getenv,
		Getwd:  os.Getwd,
		Now:    time.Now,
		Open:   open,
	})
	stop()
	os.Exit(code)
}

// open opens the database and wires the use cases to it, git and the
// person's editor.
func open(ctx context.Context, cfg config.Config, mode cmd.OpenMode) (cmd.Services, error) {
	store, err := openStore(ctx, cfg.DBPath, mode)
	if err != nil {
		return cmd.Services{}, err
	}
	tx := repository.NewTransactor(store)
	tasks := repository.NewTaskRepository(store)
	projects := repository.NewProjectRepository(store)
	git := gitrepo.New()
	textEditor := editor.New(cfg.EditorCommand, os.Stdin, os.Stdout, os.Stderr)
	return cmd.Services{
		Tasks:    usecase.NewTaskUsecase(tx, tasks, projects, git),
		Projects: usecase.NewProjectUsecase(tx, tasks, projects, git),
		Edit:     usecase.NewEditUsecase(tx, tasks, projects, git, textEditor, os.TempDir()),
		Backup:   usecase.NewBackupUsecase(repository.NewBackupper(store)),
		Close:    store.Close,
	}, nil
}

func openStore(ctx context.Context, path string, mode cmd.OpenMode) (*repository.Store, error) {
	switch mode {
	case cmd.OpenMode_ReadWrite:
		return repository.Open(ctx, path)
	case cmd.OpenMode_ReadOnly:
		return repository.OpenReadOnly(ctx, path)
	default:
		return nil, fmt.Errorf("unknown open mode %d", mode)
	}
}
