// Package cmd is ndo's command line.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/config"
	"github.com/byte4cat/ndo/internal/skill"
	"github.com/byte4cat/ndo/internal/usecase"
)

// Deps is the outside world the commands use.
type Deps struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	Getwd  func() (string, error)
	Now    func() time.Time
	// Open opens the database named by cfg as mode says and wires the use
	// cases. Commands call it only when they need it, so --help creates no
	// files.
	Open func(ctx context.Context, cfg config.Config, mode OpenMode) (Services, error)
}

// OpenMode is how a command uses the database.
type OpenMode int

const (
	// OpenMode_ReadWrite creates the database when missing and brings its
	// schema up to date.
	OpenMode_ReadWrite OpenMode = iota
	// OpenMode_ReadOnly opens an existing database without changing anything
	// (shell completion); a missing database is domain.ErrNotFound.
	OpenMode_ReadOnly
)

// Services are the use cases the commands call.
type Services struct {
	Tasks    *usecase.TaskUsecase
	Projects *usecase.ProjectUsecase
	Edit     *usecase.EditUsecase
	Backup   *usecase.BackupUsecase
	// Close releases the database.
	Close func() error
}

// Run runs ndo with args (without the program name) and returns the exit code.
func Run(ctx context.Context, args []string, deps Deps) int {
	a := &app{deps: deps}
	root := newRootCmd(a)
	root.SetArgs(args)
	root.SetIn(deps.Stdin)
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	err := root.ExecuteContext(ctx)
	if closeErr := a.close(); closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	if err != nil {
		fmt.Fprintf(deps.Stderr, "ndo: %v\n", err)
		return 1
	}
	return 0
}

// globalFlags are the flags every command accepts.
type globalFlags struct {
	json  bool
	actor string
}

// app is the state of one run: flags, settings and the services, opened
// only when a command needs them.
type app struct {
	deps     Deps
	flags    globalFlags
	services *openServices
}

// openServices are the services of this run and the settings they were
// opened with.
type openServices struct {
	Services
	cfg  config.Config
	mode OpenMode
}

// open loads the settings and opens the services to read and write.
func (a *app) open(ctx context.Context) (*openServices, error) {
	return a.openAs(ctx, OpenMode_ReadWrite)
}

// openReadOnly loads the settings and opens the existing database without
// changing it.
func (a *app) openReadOnly(ctx context.Context) (*openServices, error) {
	return a.openAs(ctx, OpenMode_ReadOnly)
}

func (a *app) openAs(ctx context.Context, mode OpenMode) (*openServices, error) {
	if a.services != nil {
		if a.services.mode != mode {
			return nil, fmt.Errorf("the database is already open in mode %d, not %d", a.services.mode, mode)
		}
		return a.services, nil
	}
	cfg, err := config.Load(config.Flags{Actor: a.flags.actor}, a.deps.Getenv)
	if err != nil {
		return nil, err
	}
	s, err := a.deps.Open(ctx, cfg, mode)
	if err != nil {
		return nil, err
	}
	a.services = &openServices{Services: s, cfg: cfg, mode: mode}
	return a.services, nil
}

func (a *app) close() error {
	if a.services == nil || a.services.Close == nil {
		return nil
	}
	return a.services.Close()
}

func (a *app) getwd() (string, error) {
	dir, err := a.deps.Getwd()
	if err != nil {
		return "", fmt.Errorf("get current directory: %w", err)
	}
	return dir, nil
}

func newRootCmd(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   "ndo",
		Short: "A to-do list shared by people and coding agents",
		Long: "ndo keeps one to-do list per git repository, plus a personal inbox.\n" +
			"Without a command it runs `ndo list`.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().BoolVar(&a.flags.json, "json", false, "print JSON for programs")
	root.PersistentFlags().StringVar(&a.flags.actor, "actor", "",
		"who is running ndo: human or agent (default $NDO_ACTOR, else human)")

	// `ndo` alone is `ndo list`, with the same flags; `ndo --skill` prints
	// the agent skill file instead and opens nothing.
	var rootList listFlags
	var printSkill bool
	addListFlags(root, &rootList)
	root.Flags().BoolVar(&printSkill, "skill", false, "print the agent skill file and exit")
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if printSkill {
			_, err := io.WriteString(a.deps.Stdout, skill.Text())
			return err
		}
		return runList(cmd.Context(), a, rootList)
	}

	root.AddCommand(
		newAddCmd(a),
		newListCmd(a),
		newShowCmd(a),
		newUpdateCmd(a),
		newStartCmd(a),
		newStopCmd(a),
		newDoneCmd(a),
		newUndoCmd(a),
		newRemoveCmd(a),
		newEditCmd(a),
		newProjectsCmd(a),
		newProjectCmd(a),
		newBranchCmd(a),
		newBackupCmd(a),
	)
	return root
}
