package config

import (
	"os"
	"strings"
	"testing"
)

func loadFrom(t *testing.T, envFile string) *AppConfig {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, name := range []string{"LUMINOUS_SERVER_MODE", "LUMINOUS_SCHOOL_TOKENS", "LUMINOUS_EDUAPI_URL", "LUMINOUS_INTERNAL_TOKEN", "LUMINOUS_MCP_TOKEN"} {
		t.Setenv(name, "")
	}
	if err := os.WriteFile(".env", []byte("LUMINOUS_AUTH_ADMIN_TOKEN=admin\n"+envFile), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRemovedSettingsAreWarnedAbout(t *testing.T) {
	if warnings := loadFrom(t, "").Warnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
	removed := []string{"LUMINOUS_MCP_TOKEN", "LUMINOUS_EDUAPI_URL", "LUMINOUS_INTERNAL_TOKEN", "LUMINOUS_SCHOOL_TOKENS"}
	env := ""
	for _, name := range removed {
		env += name + "=configured-value\n"
	}
	warnings := loadFrom(t, env).Warnings()
	if len(warnings) != len(removed) {
		t.Fatalf("got %v, want one warning for each of %v", warnings, removed)
	}
	for i, warning := range warnings {
		if !strings.HasPrefix(warning, removed[i]) || strings.Contains(warning, "configured-value") {
			t.Errorf("unexpected warning %q for %s", warning, removed[i])
		}
	}
}
