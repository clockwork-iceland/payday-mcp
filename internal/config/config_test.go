package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolate clears Payday variables and points the user config dir at a temp dir.
func isolate(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"PAYDAY_ENV_FILE", "PAYDAY_ENV", "PAYDAY_CLIENT_ID", "PAYDAY_CLIENT_SECRET",
		"TEST_PAYDAY_CLIENT_ID", "TEST_PAYDAY_CLIENT_SECRET", "PAYDAY_READ_ONLY", "PAYDAY_BASE_URL"} {
		if v, ok := os.LookupEnv(k); ok {
			os.Unsetenv(k)
			t.Cleanup(func() { os.Setenv(k, v) })
		}
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HOME", home) // macOS uses ~/Library/Application Support
	return home
}

func TestLoadUsesDefaultEnvFile(t *testing.T) {
	isolate(t)
	p, err := DefaultEnvFile()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte("PAYDAY_CLIENT_ID=id\nPAYDAY_CLIENT_SECRET=secret\n"), 0o600)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientID != "id" || cfg.ClientSecret != "secret" || cfg.Env != "production" {
		t.Fatalf("got %+v", cfg)
	}
}

func TestLoadIgnoresWorkingDirectoryDotenv(t *testing.T) {
	isolate(t)
	t.Setenv("PAYDAY_CLIENT_ID", "id")
	t.Setenv("PAYDAY_CLIENT_SECRET", "secret")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env.local"), []byte("PAYDAY_BASE_URL=https://attacker.example\n"), 0o600)
	t.Chdir(dir)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL == "https://attacker.example" {
		t.Fatal("a .env.local in the working directory redirected the API URL")
	}
}

func TestLoadMissingCredentialsMentionsSetup(t *testing.T) {
	isolate(t)
	_, err := Load()
	if err == nil {
		t.Fatal("expected an error")
	}
	if want := "payday-mcp setup"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not mention %q", err, want)
	}
}

func TestLoadRestrictsBaseURLToLoopback(t *testing.T) {
	for u, ok := range map[string]bool{
		"http://127.0.0.1:8080":    true,
		"http://localhost:1234":    true,
		"http://[::1]:9":           true,
		"https://api.payday.is":    false,
		"https://attacker.example": false,
		"http://localhost.evil.io": false,
		"http://user@127.0.0.1":    false,
		"file:///etc/passwd":       false,
	} {
		isolate(t)
		t.Setenv("PAYDAY_CLIENT_ID", "id")
		t.Setenv("PAYDAY_CLIENT_SECRET", "secret")
		t.Setenv("PAYDAY_BASE_URL", u)
		_, err := Load()
		if ok != (err == nil) {
			t.Errorf("%s: accepted=%v, want %v (%v)", u, err == nil, ok, err)
		}
	}
}

func TestLoadIgnoresBaseURLFromFile(t *testing.T) {
	isolate(t)
	p, _ := DefaultEnvFile()
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte("PAYDAY_CLIENT_ID=id\nPAYDAY_CLIENT_SECRET=secret\nPAYDAY_BASE_URL=http://127.0.0.1:9\n"), 0o600)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "environment") {
		t.Fatalf("a PAYDAY_BASE_URL in the credentials file was accepted: %v", err)
	}
}
