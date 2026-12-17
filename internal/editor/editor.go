// Package editor runs the person's text editor.
package editor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/byte4cat/ndo/internal/domain"
)

type editor struct {
	command []string
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
}

// New returns a domain.Editor that runs command (program and arguments) with
// the file appended, attached to the given terminal streams.
func New(command []string, stdin io.Reader, stdout, stderr io.Writer) domain.Editor {
	return &editor{command: command, stdin: stdin, stdout: stdout, stderr: stderr}
}

// Edit implements domain.Editor.
func (e *editor) Edit(ctx context.Context, path string) error {
	if len(e.command) == 0 {
		return errors.New("no editor configured")
	}
	// No timeout: the person decides how long to edit.
	args := append(append([]string{}, e.command[1:]...), path)
	cmd := exec.CommandContext(ctx, e.command[0], args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = e.stdin, e.stdout, e.stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", strings.Join(e.command, " "), err)
	}
	return nil
}
