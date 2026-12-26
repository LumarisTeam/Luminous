package config

import (
	"maps"
	"os"
	"strings"
	"testing"
)

const testInternalToken = "01234567890123456789012345678901"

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

func TestSchoolTokensAreReadFromEnvFile(t *testing.T) {
	other := strings.Repeat("y", 32)
	cfg := loadFrom(t, "LUMINOUS_SCHOOL_TOKENS= xauat:"+testInternalToken+" , NW-PU_1:"+other+",\n")
	if !maps.Equal(cfg.SchoolTokens, SchoolTokens{"XAUAT": testInternalToken, "NW-PU_1": other}) {
		t.Fatalf("got %d schools, want both with their own token", len(cfg.SchoolTokens))
	}
	if warnings := cfg.Warnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
}

func TestUnusableSettingsAreWarnedAbout(t *testing.T) {
	valid := "XAUAT:" + testInternalToken
	tests := []struct {
		name, env string
		schools   int
		want      []string
	}{
		{"missing", "", 0, []string{"no usable entry"}},
		{"token without code", "LUMINOUS_SCHOOL_TOKENS=" + testInternalToken, 0, []string{"entry 1", "no usable entry"}},
		{"invalid code", "LUMINOUS_SCHOOL_TOKENS=" + valid + ",A.B:" + testInternalToken, 1, []string{"entry 2"}},
		{"short token", "LUMINOUS_SCHOOL_TOKENS=" + valid + ",NWPU:short-value", 1, []string{"entry 2"}},
		{"duplicate code", "LUMINOUS_SCHOOL_TOKENS=" + valid + ",xauat:" + strings.Repeat("y", 32), 1, []string{"already configured"}},
		{"shared token", "LUMINOUS_SCHOOL_TOKENS=" + valid + ",NWPU:" + testInternalToken, 2, []string{"XAUAT and NWPU"}},
		{"removed settings", "LUMINOUS_SCHOOL_TOKENS=" + valid + "\nLUMINOUS_MCP_TOKEN=old-value\nLUMINOUS_EDUAPI_URL=https://eduapi.example\nLUMINOUS_INTERNAL_TOKEN=old-value", 1,
			[]string{"LUMINOUS_MCP_TOKEN", "LUMINOUS_EDUAPI_URL", "LUMINOUS_INTERNAL_TOKEN"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := loadFrom(t, tt.env)
			warnings := cfg.Warnings()
			if len(warnings) != len(tt.want) || len(cfg.SchoolTokens) != tt.schools {
				t.Fatalf("got %d schools and %v, want %d and %v", len(cfg.SchoolTokens), warnings, tt.schools, tt.want)
			}
			for i, warning := range warnings {
				if !strings.Contains(warning, tt.want[i]) {
					t.Errorf("got %q, want %q", warning, tt.want[i])
				}
				for _, value := range []string{testInternalToken, strings.Repeat("y", 32), "short-value", "old-value"} {
					if strings.Contains(warning, value) {
						t.Errorf("warning contains a configured secret: %s", warning)
					}
				}
			}
		})
	}
}
