// Package config loads ndo's settings from flags and the environment.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/byte4cat/ndo/internal/domain"
)

// defaultEditor is used when neither VISUAL nor EDITOR is set.
const defaultEditor = "vi"

// Config is ndo's settings for one run.
type Config struct {
	DBPath string
	Actor  domain.Actor
	// EditorCommand is the program and its arguments; the file to edit is
	// appended as the last argument.
	EditorCommand []string
}

// Flags are the settings given on the command line; empty means unset.
type Flags struct {
	Actor string
}

// Load builds the Config from flags, then environment variables, then defaults.
func Load(flags Flags, getenv func(string) string) (Config, error) {
	dbPath, err := dbPath(getenv)
	if err != nil {
		return Config{}, err
	}
	actor, err := actor(flags, getenv)
	if err != nil {
		return Config{}, err
	}
	return Config{
		DBPath:        dbPath,
		Actor:         actor,
		EditorCommand: editorCommand(getenv),
	}, nil
}

func dbPath(getenv func(string) string) (string, error) {
	if p := getenv("NDO_DB"); p != "" {
		return p, nil
	}
	// The XDG base directory spec says relative paths are invalid and must be ignored.
	if dataHome := getenv("XDG_DATA_HOME"); filepath.IsAbs(dataHome) {
		return filepath.Join(dataHome, "ndo", "ndo.db"), nil
	}
	home := getenv("HOME")
	if !filepath.IsAbs(home) {
		return "", errors.New("cannot find the database: set NDO_DB, XDG_DATA_HOME or HOME")
	}
	return filepath.Join(home, ".local", "share", "ndo", "ndo.db"), nil
}

func actor(flags Flags, getenv func(string) string) (domain.Actor, error) {
	value, source := flags.Actor, "--actor"
	if value == "" {
		value, source = getenv("NDO_ACTOR"), "NDO_ACTOR"
	}
	if value == "" {
		return domain.Actor_Human, nil
	}
	a, err := domain.ParseActor(value)
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	return a, nil
}

func editorCommand(getenv func(string) string) []string {
	for _, key := range []string{"VISUAL", "EDITOR"} {
		// Arguments are split on spaces; quoting is not supported.
		if fields := strings.Fields(getenv(key)); len(fields) > 0 {
			return fields
		}
	}
	return []string{defaultEditor}
}
