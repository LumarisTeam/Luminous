package config

import (
	"os"
	"strings"
	"testing"
)

const testInternalToken = "01234567890123456789012345678901"

func loadFrom(t *testing.T, envFile string) *AppConfig {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, name := range []string{"LUMINOUS_SERVER_MODE", "LUMINOUS_EDUAPI_URL", "LUMINOUS_INTERNAL_TOKEN", "LUMINOUS_MCP_TOKEN"} {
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

func TestEduAPIConfigIsReadFromEnvFile(t *testing.T) {
	cfg := loadFrom(t, "LUMINOUS_EDUAPI_URL=https://eduapi.example\nLUMINOUS_INTERNAL_TOKEN="+testInternalToken+"\n")
	if cfg.EduAPI != (EduAPIConfig{URL: "https://eduapi.example", InternalToken: testInternalToken}) {
		t.Fatal("values in .env were ignored")
	}
	if warnings := cfg.Warnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
}

func TestUnusableSettingsAreWarnedAbout(t *testing.T) {
	tests := []struct{ name, env, want string }{
		{"missing", "", "LUMINOUS_EDUAPI_URL"},
		{"not https", "LUMINOUS_EDUAPI_URL=http://eduapi.example\nLUMINOUS_INTERNAL_TOKEN=" + testInternalToken, "LUMINOUS_EDUAPI_URL"},
		{"no host", "LUMINOUS_EDUAPI_URL=https://\nLUMINOUS_INTERNAL_TOKEN=" + testInternalToken, "LUMINOUS_EDUAPI_URL"},
		{"missing token", "LUMINOUS_EDUAPI_URL=https://eduapi.example", "LUMINOUS_INTERNAL_TOKEN"},
		{"short token", "LUMINOUS_EDUAPI_URL=https://eduapi.example\nLUMINOUS_INTERNAL_TOKEN=short-value", "LUMINOUS_INTERNAL_TOKEN"},
		{"removed setting", "LUMINOUS_EDUAPI_URL=https://eduapi.example\nLUMINOUS_INTERNAL_TOKEN=" + testInternalToken + "\nLUMINOUS_MCP_TOKEN=old-value", "LUMINOUS_MCP_TOKEN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warnings := loadFrom(t, tt.env).Warnings()
			if len(warnings) != 1 || !strings.Contains(warnings[0], tt.want) {
				t.Fatalf("got %v, want one about %s", warnings, tt.want)
			}
			for _, value := range []string{testInternalToken, "short-value", "old-value"} {
				if strings.Contains(warnings[0], value) {
					t.Errorf("warning contains a configured secret: %s", warnings[0])
				}
			}
		})
	}
}
