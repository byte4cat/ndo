package config_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/config"
	"github.com/byte4cat/ndo/internal/domain"
)

func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestConfig_Load(t *testing.T) {
	testCases := []struct {
		Name     string
		Flags    config.Flags
		Env      map[string]string
		Expected config.Config
	}{
		{
			Name:     "defaults under HOME",
			Env:      map[string]string{"HOME": "/home/u"},
			Expected: config.Config{DBPath: "/home/u/.local/share/ndo/ndo.db", Actor: domain.Actor_Human, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "XDG_DATA_HOME",
			Env:      map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "/data"},
			Expected: config.Config{DBPath: "/data/ndo/ndo.db", Actor: domain.Actor_Human, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "relative XDG_DATA_HOME is ignored",
			Env:      map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "data"},
			Expected: config.Config{DBPath: "/home/u/.local/share/ndo/ndo.db", Actor: domain.Actor_Human, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "NDO_DB overrides XDG",
			Env:      map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "/data", "NDO_DB": "/x/my.db"},
			Expected: config.Config{DBPath: "/x/my.db", Actor: domain.Actor_Human, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "NDO_ACTOR",
			Env:      map[string]string{"NDO_DB": "/x.db", "NDO_ACTOR": "agent"},
			Expected: config.Config{DBPath: "/x.db", Actor: domain.Actor_Agent, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "--actor beats NDO_ACTOR",
			Flags:    config.Flags{Actor: "human"},
			Env:      map[string]string{"NDO_DB": "/x.db", "NDO_ACTOR": "agent"},
			Expected: config.Config{DBPath: "/x.db", Actor: domain.Actor_Human, EditorCommand: []string{"vi"}},
		},
		{
			Name:     "VISUAL beats EDITOR and keeps arguments",
			Env:      map[string]string{"NDO_DB": "/x.db", "VISUAL": "code --wait", "EDITOR": "nano"},
			Expected: config.Config{DBPath: "/x.db", Actor: domain.Actor_Human, EditorCommand: []string{"code", "--wait"}},
		},
		{
			Name:     "EDITOR when VISUAL is blank",
			Env:      map[string]string{"NDO_DB": "/x.db", "VISUAL": "  ", "EDITOR": "nvim"},
			Expected: config.Config{DBPath: "/x.db", Actor: domain.Actor_Human, EditorCommand: []string{"nvim"}},
		},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			cfg, err := config.Load(tc.Flags, envFrom(tc.Env))
			require.NoError(t, err)
			assert.Equal(t, tc.Expected, cfg)
		})
	}
}

func TestConfig_Load_Errors(t *testing.T) {
	testCases := []struct {
		Name     string
		Flags    config.Flags
		Env      map[string]string
		Expected error
	}{
		{
			Name:     "unknown actor flag",
			Flags:    config.Flags{Actor: "robot"},
			Env:      map[string]string{"NDO_DB": "/x.db"},
			Expected: domain.ErrInvalidInput,
		},
		{
			Name:     "unknown NDO_ACTOR",
			Env:      map[string]string{"NDO_DB": "/x.db", "NDO_ACTOR": "Agent"},
			Expected: domain.ErrInvalidInput,
		},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			_, err := config.Load(tc.Flags, envFrom(tc.Env))
			assert.ErrorIs(t, err, tc.Expected)
		})
	}

	t.Run("no HOME and no override", func(t *testing.T) {
		_, err := config.Load(config.Flags{}, envFrom(nil))
		assert.Error(t, err)
	})
}
