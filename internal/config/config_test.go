package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{
		"GOOGLE_CLIENT_ID":     "id",
		"GOOGLE_CLIENT_SECRET": "secret",
		"LLM_MODEL":            "gpt-4o-mini",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.LLMBaseURL != "https://api.openai.com/v1" {
		t.Errorf("LLMBaseURL = %q", c.LLMBaseURL)
	}
	if c.DBPath != "./email-cleanup.db" {
		t.Errorf("DBPath = %q", c.DBPath)
	}
	if c.Addr != "127.0.0.1:8080" {
		t.Errorf("Addr = %q", c.Addr)
	}
	if got := c.RedirectURL(); got != "http://127.0.0.1:8080/auth/callback" {
		t.Errorf("RedirectURL = %q", got)
	}
}

func TestLoadTrimsTrailingSlashFromBaseURL(t *testing.T) {
	c, err := Load(env(map[string]string{
		"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "s", "LLM_MODEL": "m",
		"LLM_BASE_URL": "http://localhost:11434/v1/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.LLMBaseURL != "http://localhost:11434/v1" {
		t.Errorf("LLMBaseURL = %q", c.LLMBaseURL)
	}
}

func TestLoadReportsMissing(t *testing.T) {
	_, err := Load(env(map[string]string{}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, k := range []string{"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "LLM_MODEL"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error %q does not mention %s", err, k)
		}
	}
}

func TestLoadRejectsNonLoopback(t *testing.T) {
	base := map[string]string{"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "s", "LLM_MODEL": "m"}
	for _, addr := range []string{"0.0.0.0:8080", "192.168.1.5:8080", ":8080"} {
		base["ADDR"] = addr
		if _, err := Load(env(base)); err == nil {
			t.Errorf("ADDR %q accepted", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:9000", "localhost:8080", "[::1]:8080"} {
		base["ADDR"] = addr
		if _, err := Load(env(base)); err != nil {
			t.Errorf("ADDR %q rejected: %v", addr, err)
		}
	}
}

func TestLoadDotEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nEC_TEST_A=from-file\nexport EC_TEST_B=\"quoted\"\nEC_TEST_C=from-file\n\nnot a pair\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EC_TEST_C", "from-env")
	t.Cleanup(func() { os.Unsetenv("EC_TEST_A"); os.Unsetenv("EC_TEST_B") })

	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("EC_TEST_A"); got != "from-file" {
		t.Errorf("A = %q", got)
	}
	if got := os.Getenv("EC_TEST_B"); got != "quoted" {
		t.Errorf("B = %q", got)
	}
	if got := os.Getenv("EC_TEST_C"); got != "from-env" {
		t.Errorf("C = %q (existing env must win)", got)
	}
}

func TestLoadDotEnvMissingFileIsFine(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "nope")); err != nil {
		t.Fatal(err)
	}
}
