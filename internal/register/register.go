// Package register adds (or removes) the payday-mcp server in the
// configuration of MCP clients: Claude Code, Claude Desktop and Codex.
package register

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Server is what gets registered: a stdio server started as Command with Env.
type Server struct {
	Name    string            // e.g. "payday" or "payday-test"
	Command string            // absolute path to the payday-mcp binary
	Env     map[string]string // e.g. PAYDAY_ENV=test, PAYDAY_READ_ONLY=true
}

// Client is one MCP client application.
type Client interface {
	ID() string    // short flag name, e.g. "claude-code"
	Label() string // human name, e.g. "Claude Code"
	Detect() bool  // installed on this machine?
	Register(ctx context.Context, s Server) (note string, err error)
	Unregister(ctx context.Context, name string) error
}

// Env holds the locations clients are looked up in; tests point it at temp dirs.
type Env struct {
	Home      string                                                                 // user home directory
	ConfigDir string                                                                 // os.UserConfigDir()
	GOOS      string                                                                 // runtime.GOOS
	LookPath  func(string) (string, error)                                           // exec.LookPath
	Run       func(ctx context.Context, name string, args ...string) ([]byte, error) // runs a CLI
	// Attach runs a CLI connected to the user's terminal, for tools that ask
	// their own questions (Hermes). Nil when there is no interactive terminal.
	Attach func(ctx context.Context, name string, args ...string) error
}

// DefaultEnv describes the real machine. interactive says whether a user is
// at the terminal to answer other tools' prompts.
func DefaultEnv(interactive bool) Env {
	home, _ := os.UserHomeDir()
	cfg, _ := os.UserConfigDir()
	e := Env{Home: home, ConfigDir: cfg, GOOS: runtime.GOOS, LookPath: exec.LookPath, Run: run}
	if interactive {
		e.Attach = attach
	}
	return e
}

func attach(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	return cmd.CombinedOutput()
}

// Clients returns every supported client, in display order.
func Clients(e Env) []Client {
	return []Client{claudeCode{e}, claudeDesktop{e}, codex{e}, hermes{e}}
}

// envArgs returns KEY=value pairs sorted by key, for stable command lines.
func envArgs(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k + "=" + env[k]
	}
	return out
}

// ---- Claude Code ----------------------------------------------------------

type claudeCode struct{ e Env }

func (claudeCode) ID() string    { return "claude-code" }
func (claudeCode) Label() string { return "Claude Code" }
func (c claudeCode) Detect() bool {
	_, err := c.e.LookPath("claude")
	return err == nil
}

func (c claudeCode) Register(ctx context.Context, s Server) (string, error) {
	// `add` refuses an existing name, so replace it.
	c.e.Run(ctx, "claude", "mcp", "remove", s.Name, "--scope", "user")
	args := []string{"mcp", "add", s.Name, "--scope", "user"}
	for _, kv := range envArgs(s.Env) {
		args = append(args, "-e", kv)
	}
	args = append(args, "--", s.Command)
	if out, err := c.e.Run(ctx, "claude", args...); err != nil {
		return "", fmt.Errorf("claude mcp add: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return "available in new Claude Code sessions", nil
}

func (c claudeCode) Unregister(ctx context.Context, name string) error {
	if out, err := c.e.Run(ctx, "claude", "mcp", "remove", name, "--scope", "user"); err != nil {
		return fmt.Errorf("claude mcp remove: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ---- Claude Desktop -------------------------------------------------------

type claudeDesktop struct{ e Env }

func (claudeDesktop) ID() string    { return "claude-desktop" }
func (claudeDesktop) Label() string { return "Claude Desktop" }

// configPath is where Claude Desktop keeps its MCP servers.
func (c claudeDesktop) configPath() string {
	if c.e.GOOS == "darwin" {
		return filepath.Join(c.e.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	}
	// Windows: %AppData%\Claude; Linux builds: ~/.config/Claude.
	return filepath.Join(c.e.ConfigDir, "Claude", "claude_desktop_config.json")
}

func (c claudeDesktop) Detect() bool {
	st, err := os.Stat(filepath.Dir(c.configPath()))
	return err == nil && st.IsDir()
}

func (c claudeDesktop) Register(_ context.Context, s Server) (string, error) {
	entry := map[string]any{"command": s.Command, "args": []string{}}
	if len(s.Env) > 0 {
		entry["env"] = s.Env
	}
	err := editJSON(c.configPath(), func(cfg map[string]any) error {
		servers, _ := cfg["mcpServers"].(map[string]any)
		if servers == nil {
			if _, exists := cfg["mcpServers"]; exists {
				return errors.New(`"mcpServers" is not an object`)
			}
			servers = map[string]any{}
		}
		servers[s.Name] = entry
		cfg["mcpServers"] = servers
		return nil
	})
	if err != nil {
		return "", err
	}
	return "restart Claude Desktop to load it", nil
}

func (c claudeDesktop) Unregister(_ context.Context, name string) error {
	return editJSON(c.configPath(), func(cfg map[string]any) error {
		if servers, ok := cfg["mcpServers"].(map[string]any); ok {
			delete(servers, name)
		}
		return nil
	})
}

// editJSON loads a JSON object (or starts an empty one), applies change, and
// writes it back atomically, keeping a .bak copy of the previous file and its
// permissions. Unknown keys are preserved.
func editJSON(path string, change func(map[string]any) error) error {
	cfg := map[string]any{}
	mode := os.FileMode(0o600)
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(bytes.TrimSpace(old)) > 0 {
			if err := json.Unmarshal(old, &cfg); err != nil {
				return fmt.Errorf("%s is not valid JSON, not touching it: %w", path, err)
			}
		}
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	case os.IsNotExist(err):
	default:
		return err
	}
	if err := change(cfg); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if old != nil {
		if err := os.WriteFile(path+".bak", old, mode); err != nil {
			return err
		}
	}
	return atomicWrite(path, append(out, '\n'), mode)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---- Codex (CLI and desktop app share ~/.codex/config.toml) ---------------

type codex struct{ e Env }

func (codex) ID() string    { return "codex" }
func (codex) Label() string { return "Codex (CLI and app)" }

func (c codex) home() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	return filepath.Join(c.e.Home, ".codex")
}

func (c codex) hasCLI() bool {
	_, err := c.e.LookPath("codex")
	return err == nil
}

func (c codex) Detect() bool {
	if c.hasCLI() {
		return true
	}
	st, err := os.Stat(c.home())
	return err == nil && st.IsDir()
}

func (c codex) Register(ctx context.Context, s Server) (string, error) {
	note := "available in new Codex sessions (CLI and app)"
	// The codex CLI refuses to run if its home folder doesn't exist yet
	// (installed but never started).
	if err := os.MkdirAll(c.home(), 0o700); err != nil {
		return "", err
	}
	if c.hasCLI() {
		c.e.Run(ctx, "codex", "mcp", "remove", s.Name)
		args := []string{"mcp", "add", s.Name}
		for _, kv := range envArgs(s.Env) {
			args = append(args, "--env", kv)
		}
		args = append(args, "--", s.Command)
		if out, err := c.e.Run(ctx, "codex", args...); err != nil {
			return "", fmt.Errorf("codex mcp add: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return note, nil
	}
	// Desktop app only: edit config.toml directly.
	if err := c.editTOML(s.Name, tomlBlock(s)); err != nil {
		return "", err
	}
	return note, nil
}

func (c codex) Unregister(ctx context.Context, name string) error {
	if c.hasCLI() {
		if out, err := c.e.Run(ctx, "codex", "mcp", "remove", name); err != nil {
			return fmt.Errorf("codex mcp remove: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return c.editTOML(name, "")
}

// tomlBlock renders [mcp_servers.<name>] for Codex's config.toml.
func tomlBlock(s Server) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[mcp_servers.%s]\ncommand = %s\nargs = []\n", s.Name, tomlString(s.Command))
	if len(s.Env) > 0 {
		b.WriteString("\n[mcp_servers." + s.Name + ".env]\n")
		for _, kv := range envArgs(s.Env) {
			k, v, _ := strings.Cut(kv, "=")
			fmt.Fprintf(&b, "%s = %s\n", k, tomlString(v))
		}
	}
	return b.String()
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

// editTOML replaces the [mcp_servers.<name>] table (and its sub-tables) in
// config.toml with block, or removes it when block is empty. Everything else
// is kept byte for byte.
func (c codex) editTOML(name, block string) error {
	path := filepath.Join(c.home(), "config.toml")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	header := "[mcp_servers." + name + "]"
	sub := "[mcp_servers." + name + "."
	var kept []string
	skipping := false
	for _, line := range strings.SplitAfter(string(old), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			skipping = t == header || strings.HasPrefix(t, sub)
		}
		if !skipping && line != "" {
			kept = append(kept, line)
		}
	}
	out := strings.TrimRight(strings.Join(kept, ""), "\n")
	if block != "" {
		if out != "" {
			out += "\n\n"
		}
		out += strings.TrimRight(block, "\n")
	}
	if out != "" {
		out += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if old != nil {
		if err := os.WriteFile(path+".bak", old, mode); err != nil {
			return err
		}
	}
	return atomicWrite(path, []byte(out), mode)
}

// ---- Hermes Agent -----------------------------------------------------------

type hermes struct{ e Env }

func (hermes) ID() string    { return "hermes" }
func (hermes) Label() string { return "Hermes" }
func (h hermes) Detect() bool {
	_, err := h.e.LookPath("hermes")
	return err == nil
}

// HermesArgs is the `hermes mcp add` command line for s.
func HermesArgs(s Server) []string {
	args := []string{"mcp", "add", s.Name, "--command", s.Command}
	if kv := envArgs(s.Env); len(kv) > 0 {
		args = append(append(args, "--env"), kv...)
	}
	return args
}

// Register runs `hermes mcp add` in the terminal. Hermes starts the server to
// list its tools and asks which to enable (and whether to overwrite an
// existing entry), so it needs the user; without a terminal it is skipped.
func (h hermes) Register(ctx context.Context, s Server) (string, error) {
	if h.e.Attach == nil {
		return "", fmt.Errorf("needs an interactive terminal; run: hermes %s", strings.Join(HermesArgs(s), " "))
	}
	fmt.Println("\n  Hermes will now test the server and ask which tools to enable (answer Y for all):")
	if err := h.e.Attach(ctx, "hermes", HermesArgs(s)...); err != nil {
		return "", fmt.Errorf("hermes mcp add: %v", err)
	}
	return "check above that Hermes saved it (hermes mcp list)", nil
}

func (h hermes) Unregister(ctx context.Context, name string) error {
	if h.e.Attach == nil {
		return fmt.Errorf("needs an interactive terminal; run: hermes mcp remove %s", name)
	}
	return h.e.Attach(ctx, "hermes", "mcp", "remove", name)
}

// GenericJSON is the mcpServers entry most other clients (Cursor, Windsurf,
// Cline, …) accept in their JSON config.
func GenericJSON(s Server) string {
	entry := map[string]any{"command": s.Command, "args": []string{}}
	if len(s.Env) > 0 {
		entry["env"] = s.Env
	}
	out, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{s.Name: entry}}, "", "  ")
	return string(out)
}
