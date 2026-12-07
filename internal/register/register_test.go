package register

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type fakeEnv struct {
	Env
	calls [][]string
}

func newEnv(t *testing.T, onPath ...string) *fakeEnv {
	t.Helper()
	t.Setenv("CODEX_HOME", "")
	f := &fakeEnv{}
	home := t.TempDir()
	f.Env = Env{Home: home, ConfigDir: filepath.Join(home, ".config"), GOOS: "linux",
		LookPath: func(name string) (string, error) {
			for _, p := range onPath {
				if p == name {
					return "/usr/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			f.calls = append(f.calls, append([]string{name}, args...))
			return nil, nil
		}}
	return f
}

var srv = Server{Name: "payday", Command: "/home/u/.config/payday-mcp/bin/payday-mcp",
	Env: map[string]string{"PAYDAY_READ_ONLY": "true", "PAYDAY_ENV": "test"}}

func TestClaudeCodeUsesCLI(t *testing.T) {
	f := newEnv(t, "claude")
	c := claudeCode{f.Env}
	if !c.Detect() {
		t.Fatal("not detected")
	}
	if _, err := c.Register(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"claude", "mcp", "remove", "payday", "--scope", "user"},
		{"claude", "mcp", "add", "payday", "--scope", "user", "-e", "PAYDAY_ENV=test", "-e", "PAYDAY_READ_ONLY=true", "--", srv.Command},
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls:\n%v\nwant:\n%v", f.calls, want)
	}
	if (claudeCode{newEnv(t).Env}).Detect() {
		t.Error("detected without claude on PATH")
	}
}

func TestClaudeDesktopMergesConfig(t *testing.T) {
	f := newEnv(t)
	c := claudeDesktop{f.Env}
	if c.Detect() {
		t.Fatal("detected before the app's folder exists")
	}
	path := c.configPath()
	os.MkdirAll(filepath.Dir(path), 0o755)
	orig := `{"globalShortcut":"Ctrl+Space","mcpServers":{"other":{"command":"x"}}}`
	os.WriteFile(path, []byte(orig), 0o644)
	if !c.Detect() {
		t.Fatal("not detected")
	}
	if _, err := c.Register(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := cfg["mcpServers"].(map[string]any)
	if cfg["globalShortcut"] != "Ctrl+Space" || servers["other"] == nil {
		t.Errorf("other settings lost: %s", raw)
	}
	p := servers["payday"].(map[string]any)
	if p["command"] != srv.Command || p["env"].(map[string]any)["PAYDAY_ENV"] != "test" {
		t.Errorf("bad entry: %v", p)
	}
	if b, _ := os.ReadFile(path + ".bak"); string(b) != orig {
		t.Errorf("backup = %q", b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("mode changed to %v", st.Mode().Perm())
	}
	if err := c.Unregister(context.Background(), "payday"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), `"payday"`) || !strings.Contains(string(raw), `"other"`) {
		t.Errorf("unregister: %s", raw)
	}
}

func TestClaudeDesktopLeavesInvalidJSONAlone(t *testing.T) {
	f := newEnv(t)
	c := claudeDesktop{f.Env}
	path := c.configPath()
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{"mcpServers": {`), 0o644)
	if _, err := c.Register(context.Background(), srv); err == nil {
		t.Fatal("expected an error")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"mcpServers": {` {
		t.Fatalf("file modified: %q", b)
	}
}

func TestClaudeDesktopPathOnMac(t *testing.T) {
	f := newEnv(t)
	f.GOOS = "darwin"
	want := filepath.Join(f.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	if got := (claudeDesktop{f.Env}).configPath(); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestCodexUsesCLIWhenPresent(t *testing.T) {
	f := newEnv(t, "codex")
	if _, err := (codex{f.Env}).Register(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"codex", "mcp", "remove", "payday"},
		{"codex", "mcp", "add", "payday", "--env", "PAYDAY_ENV=test", "--env", "PAYDAY_READ_ONLY=true", "--", srv.Command},
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls:\n%v\nwant:\n%v", f.calls, want)
	}
}

func TestCodexEditsTOMLWithoutCLI(t *testing.T) {
	f := newEnv(t)
	c := codex{f.Env}
	os.MkdirAll(c.home(), 0o700)
	path := filepath.Join(c.home(), "config.toml")
	orig := "model = \"gpt-5\"\n\n[mcp_servers.payday]\ncommand = \"/old\"\n\n[mcp_servers.payday.env]\nX = \"1\"\n\n[mcp_servers.other]\ncommand = \"keep\"\n"
	os.WriteFile(path, []byte(orig), 0o600)
	if !c.Detect() {
		t.Fatal("not detected via ~/.codex")
	}
	if _, err := c.Register(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	s := string(got)
	for _, want := range []string{`model = "gpt-5"`, "[mcp_servers.other]\ncommand = \"keep\"",
		"[mcp_servers.payday]\ncommand = \"" + srv.Command + "\"", "[mcp_servers.payday.env]\nPAYDAY_ENV = \"test\"\nPAYDAY_READ_ONLY = \"true\""} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "/old") || strings.Contains(s, `X = "1"`) || strings.Count(s, "[mcp_servers.payday]") != 1 {
		t.Errorf("old block not replaced:\n%s", s)
	}
	if len(f.calls) != 0 {
		t.Errorf("ran commands without a CLI: %v", f.calls)
	}
	if err := c.Unregister(context.Background(), "payday"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if strings.Contains(string(got), "payday") || !strings.Contains(string(got), "[mcp_servers.other]") {
		t.Errorf("unregister:\n%s", got)
	}
}

func TestTOMLStringEscapes(t *testing.T) {
	if got := tomlString(`C:\Users\a "b"`); got != `"C:\\Users\\a \"b\""` {
		t.Fatalf("got %s", got)
	}
}

func TestHermesRunsInTerminalOnly(t *testing.T) {
	f := newEnv(t, "hermes")
	if _, err := (hermes{f.Env}).Register(context.Background(), srv); err == nil || !strings.Contains(err.Error(), "hermes mcp add payday --command") {
		t.Fatalf("without a terminal it should explain the command, got %v", err)
	}
	var got []string
	f.Attach = func(_ context.Context, name string, args ...string) error {
		got = append([]string{name}, args...)
		return nil
	}
	if _, err := (hermes{f.Env}).Register(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	want := []string{"hermes", "mcp", "add", "payday", "--command", srv.Command, "--env", "PAYDAY_ENV=test", "PAYDAY_READ_ONLY=true"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
