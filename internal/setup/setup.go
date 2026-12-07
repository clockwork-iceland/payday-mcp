// Package setup implements `payday-mcp setup`: ask for Payday API credentials,
// check them against Payday, and store them in a private per-user dotenv file.
package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/clockwork-iceland/payday-mcp/internal/payday"
)

// Options controls a setup run. Zero values are filled in by Run.
type Options struct {
	Test       bool   // configure sandbox credentials (TEST_PAYDAY_*)
	Path       string // dotenv file to write
	BaseURL    string // Payday API URL; defaults to production or sandbox
	Executable string // path to the payday-mcp binary, for printed instructions

	// ReadSecret reads one line without echoing it. Nil reads a visible line,
	// which is what happens when stdin is not a terminal.
	ReadSecret func() (string, error)
}

// Run asks for credentials on in, verifies them, writes them to opts.Path and
// prints how to register the server. Nothing is written if verification fails.
func Run(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	if opts.BaseURL == "" {
		opts.BaseURL = payday.ProductionURL
		if opts.Test {
			opts.BaseURL = payday.SandboxURL
		}
	}
	prefix, label := "PAYDAY_", "production"
	if opts.Test {
		prefix, label = "TEST_PAYDAY_", "sandbox"
	}

	fmt.Fprintf(out, "Payday %s setup\n\n", label)
	fmt.Fprintln(out, "Create an API app in Payday under Company settings → API, then paste its credentials.")
	if opts.Test {
		fmt.Fprintln(out, "Use credentials from your Payday sandbox account (api.test.payday.is).")
	}
	fmt.Fprintln(out)

	lines := bufio.NewReader(in)
	readLine := func() (string, error) {
		s, err := lines.ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && s != "") {
			return "", err
		}
		return strings.TrimSpace(s), nil
	}
	readSecret := opts.ReadSecret
	if readSecret == nil {
		readSecret = readLine
	}

	fmt.Fprint(out, "Client ID: ")
	id, err := readLine()
	if err != nil {
		return fmt.Errorf("reading client ID: %w", err)
	}
	fmt.Fprint(out, "Client secret (input hidden): ")
	secret, err := readSecret()
	if opts.ReadSecret != nil {
		fmt.Fprintln(out) // the hidden prompt swallows the newline
	}
	if err != nil {
		return fmt.Errorf("reading client secret: %w", err)
	}
	secret = strings.TrimSpace(secret)
	if id == "" || secret == "" {
		return errors.New("client ID and secret are both required")
	}

	fmt.Fprint(out, "\nChecking with Payday… ")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var company struct{ Name string }
	if err := payday.New(opts.BaseURL, id, secret).JSON(ctx, "GET", "/companies/me", nil, nil, &company); err != nil {
		fmt.Fprintln(out, "failed.")
		return fmt.Errorf("Payday rejected the credentials (nothing was saved): %w", err)
	}
	name := company.Name
	if name == "" {
		name = "(unnamed company)"
	}
	fmt.Fprintf(out, "OK, connected to: %s\n", name)

	if err := writeEnv(opts.Path, map[string]string{prefix + "CLIENT_ID": id, prefix + "CLIENT_SECRET": secret}); err != nil {
		return fmt.Errorf("saving credentials: %w", err)
	}
	if runtime.GOOS == "windows" {
		// Mode bits don't set Windows ACLs; the file inherits its folder's access.
		fmt.Fprintf(out, "Saved to %s (in your user profile).\n\n", opts.Path)
	} else {
		fmt.Fprintf(out, "Saved to %s (readable only by you).\n\n", opts.Path)
	}
	PrintRegistration(out, opts.Executable, opts.Test)
	return nil
}

// PrintRegistration prints how to register the server at exe with Claude
// Code, Claude Desktop and other clients.
func PrintRegistration(out io.Writer, exe string, test bool) {
	if exe == "" {
		exe = "payday-mcp"
	}
	name, env, envJSON := "payday", "", ""
	if test {
		name, env, envJSON = "payday-test", " -e PAYDAY_ENV=test", `, "env": { "PAYDAY_ENV": "test" }`
	}
	fmt.Fprintln(out, "Next, register the server with your AI client.")
	fmt.Fprintln(out, "\nClaude Code:")
	fmt.Fprintf(out, "  claude mcp add %s --scope user%s -- %s\n", name, env, quote(exe))
	fmt.Fprintln(out, "\nClaude Desktop (claude_desktop_config.json, under \"mcpServers\"):")
	fmt.Fprintf(out, "  %q: { \"command\": %q%s }\n", name, exe, envJSON)
	fmt.Fprintln(out, "\nAdd -e PAYDAY_READ_ONLY=true (or \"PAYDAY_READ_ONLY\": \"true\") to start read-only.")
	if !test {
		fmt.Fprintf(out, "To also set up a sandbox: %s setup --test\n", quote(exe))
	}
}

func quote(s string) string {
	if strings.ContainsAny(s, " '\"\\$`") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// writeEnv sets keys in the dotenv file at path, keeping its other lines. The
// directory is created 0700 and the file is replaced atomically with mode 0600.
func writeEnv(path string, set map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := checkPrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	var kept []string
	if raw, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			k, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
			if _, replaced := set[strings.TrimSpace(k)]; ok && replaced {
				continue
			}
			kept = append(kept, line)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		kept = []string{"# Written by `payday-mcp setup`. Keep this file private."}
	}
	for _, k := range []string{"PAYDAY_CLIENT_ID", "PAYDAY_CLIENT_SECRET", "TEST_PAYDAY_CLIENT_ID", "TEST_PAYDAY_CLIENT_SECRET"} {
		if v, ok := set[k]; ok {
			kept = append(kept, k+"="+v)
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".env-*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.WriteString(strings.Join(kept, "\n") + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
