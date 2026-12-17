// Package gitrepo reads git checkouts by running the git command.
package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
)

// commandTimeout bounds one git command. They are all local reads; walking
// the history for the root commit is the slowest and takes well under a
// second on large repositories.
const commandTimeout = 10 * time.Second

// projectConfigKey is the local git config key that links a checkout to a
// project created by split or relink.
const projectConfigKey = "ndo.project"

type git struct{}

// New returns a domain.Git that runs the git found in PATH.
func New() domain.Git {
	return &git{}
}

// Inspect implements domain.Git.
func (g *git) Inspect(ctx context.Context, dir string) (domain.Checkout, error) {
	inside, err := g.run(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if isNotRepository(err) {
			return domain.Checkout{}, domain.ErrNotRepository
		}
		return domain.Checkout{}, err
	}
	if inside != "true" {
		return domain.Checkout{}, domain.ErrNotRepository
	}

	checkout := domain.Checkout{Dir: dir}
	if checkout.MainPath, err = g.mainWorktree(ctx, dir); err != nil {
		return domain.Checkout{}, err
	}
	if checkout.RootCommit, err = g.rootCommit(ctx, dir); err != nil {
		return domain.Checkout{}, err
	}
	branch, found, err := g.runOptional(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return domain.Checkout{}, err
	}
	if found {
		checkout.Branch = domain.Branch(branch)
	}
	remote, found, err := g.runOptional(ctx, dir, "config", "--get", "remote.origin.url")
	if err != nil {
		return domain.Checkout{}, err
	}
	if found {
		checkout.RemoteURL = StripCredentials(remote)
	}
	linked, found, err := g.runOptional(ctx, dir, "config", "--get", projectConfigKey)
	if err != nil {
		return domain.Checkout{}, err
	}
	if found {
		checkout.LinkedProjectID = domain.ProjectID(strings.ToLower(linked))
	}
	return checkout, nil
}

// LocalBranches implements domain.Git.
func (g *git) LocalBranches(ctx context.Context, dir string) ([]domain.Branch, error) {
	out, err := g.run(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	var branches []domain.Branch
	for line := range strings.Lines(out) {
		name := strings.TrimPrefix(strings.TrimSpace(line), "refs/heads/")
		if name != "" {
			branches = append(branches, domain.Branch(name))
		}
	}
	return branches, nil
}

// LinkProject implements domain.Git.
func (g *git) LinkProject(ctx context.Context, dir string, id domain.ProjectID) error {
	// --local is the repository's shared config, so every worktree follows it.
	_, err := g.run(ctx, dir, "config", "--local", projectConfigKey, string(id))
	return err
}

// mainWorktree returns the path of the repository's main worktree, which is
// the same from every linked worktree.
func (g *git) mainWorktree(ctx context.Context, dir string) (string, error) {
	out, err := g.run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		if path, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), "worktree "); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("git worktree list in %s: no worktree listed", dir)
}

// rootCommit returns the smallest parentless commit reachable from HEAD, or
// "" when HEAD has no commit yet.
func (g *git) rootCommit(ctx context.Context, dir string) (string, error) {
	if _, found, err := g.runOptional(ctx, dir, "rev-parse", "--quiet", "--verify", "HEAD^{commit}"); err != nil || !found {
		return "", err
	}
	out, err := g.run(ctx, dir, "rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return "", err
	}
	roots := strings.Fields(out)
	if len(roots) == 0 {
		return "", fmt.Errorf("git rev-list in %s: no root commit", dir)
	}
	return slices.Min(roots), nil
}

// runOptional runs a git command whose exit status 1 means "nothing there"
// (an unset config key, a detached HEAD, a missing ref).
func (g *git) runOptional(ctx context.Context, dir string, args ...string) (string, bool, error) {
	out, err := g.run(ctx, dir, args...)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return out, true, nil
}

func (g *git) run(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// Untranslated messages so isNotRepository can recognise them.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &commandError{args: args, dir: dir, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return strings.TrimSpace(stdout.String()), nil
}

type commandError struct {
	args   []string
	dir    string
	stderr string
	err    error
}

func (e *commandError) Error() string {
	msg := fmt.Sprintf("git %s in %s: %v", strings.Join(e.args, " "), e.dir, e.err)
	if e.stderr != "" {
		msg += ": " + e.stderr
	}
	return msg
}

func (e *commandError) Unwrap() error { return e.err }

func isNotRepository(err error) bool {
	var cmdErr *commandError
	return errors.As(err, &cmdErr) && strings.Contains(cmdErr.stderr, "not a git repository")
}

// StripCredentials removes the user name, password or token from a remote
// URL so it can be stored and shown. scp-like addresses (git@host:path) carry
// no secret and are kept as they are.
func StripCredentials(remote string) string {
	if !strings.Contains(remote, "://") {
		return remote
	}
	u, err := url.Parse(remote)
	if err != nil {
		// An unparsable URL might still hold a secret, so it is not kept.
		return ""
	}
	u.User = nil
	return u.String()
}
