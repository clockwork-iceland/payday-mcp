// Package config loads payday-mcp settings from the environment and an optional dotenv file.
package config

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/clockwork-iceland/payday-mcp/internal/payday"
)

type Config struct {
	Env          string // "production" or "test"
	BaseURL      string
	ClientID     string
	ClientSecret string
	ReadOnly     bool
}

// DefaultEnvFile is where `payday-mcp setup` stores credentials:
// $XDG_CONFIG_HOME/payday-mcp/env on Linux (usually ~/.config/payday-mcp/env),
// ~/Library/Application Support/payday-mcp/env on macOS, %AppData%\payday-mcp\env on Windows.
func DefaultEnvFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "payday-mcp", "env"), nil
}

// Load reads settings. Real environment variables win over values in the dotenv
// file named by PAYDAY_ENV_FILE, or DefaultEnvFile() if that is unset and exists.
// The working directory is deliberately never searched: MCP clients start the
// server inside whatever project is open, and a project-supplied dotenv could
// redirect PAYDAY_BASE_URL and capture the credentials.
//
//	PAYDAY_ENV            production (default) | test
//	PAYDAY_CLIENT_ID      OAuth client id (TEST_PAYDAY_CLIENT_ID is preferred when PAYDAY_ENV=test)
//	PAYDAY_CLIENT_SECRET  OAuth client secret (TEST_PAYDAY_CLIENT_SECRET likewise)
//	PAYDAY_READ_ONLY      true to expose only read tools
//	PAYDAY_BASE_URL       override the API URL with a localhost mock (testing only)
func Load() (*Config, error) {
	file := map[string]string{}
	path, explicit := os.LookupEnv("PAYDAY_ENV_FILE")
	if !explicit {
		path, _ = DefaultEnvFile() // "" if there is no config dir
	}
	if path != "" {
		vals, err := ReadDotenv(path)
		if err != nil && (explicit || !os.IsNotExist(err)) {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		file = vals
	}
	get := func(key string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return file[key]
	}

	cfg := &Config{Env: strings.ToLower(get("PAYDAY_ENV"))}
	switch cfg.Env {
	case "", "prod", "production":
		cfg.Env, cfg.BaseURL = "production", payday.ProductionURL
		cfg.ClientID, cfg.ClientSecret = get("PAYDAY_CLIENT_ID"), get("PAYDAY_CLIENT_SECRET")
	case "test", "sandbox":
		cfg.Env, cfg.BaseURL = "test", payday.SandboxURL
		cfg.ClientID, cfg.ClientSecret = first(get("TEST_PAYDAY_CLIENT_ID"), get("PAYDAY_CLIENT_ID")),
			first(get("TEST_PAYDAY_CLIENT_SECRET"), get("PAYDAY_CLIENT_SECRET"))
	default:
		return nil, fmt.Errorf("PAYDAY_ENV must be production or test, got %q", cfg.Env)
	}
	if _, inFile := file["PAYDAY_BASE_URL"]; inFile {
		return nil, fmt.Errorf("PAYDAY_BASE_URL is only read from the environment, not from %s; remove it from that file", path)
	}
	if u := os.Getenv("PAYDAY_BASE_URL"); u != "" {
		if !isLoopbackURL(u) {
			return nil, fmt.Errorf("PAYDAY_BASE_URL may only point at localhost (for testing against a mock server); use PAYDAY_ENV to choose production or the sandbox")
		}
		cfg.BaseURL = u
	}
	switch strings.ToLower(get("PAYDAY_READ_ONLY")) {
	case "1", "true", "yes":
		cfg.ReadOnly = true
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, fmt.Errorf("missing Payday credentials: run `payday-mcp setup`, or set PAYDAY_CLIENT_ID and PAYDAY_CLIENT_SECRET (Payday → Company settings → API)")
	}
	return cfg, nil
}

// isLoopbackURL reports whether u is an http(s) URL on localhost or a loopback
// IP. Anything else could send the credentials to a third party.
func isLoopbackURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.User != nil {
		return false
	}
	host := p.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ReadDotenv parses KEY=value lines, ignoring blanks, comments and an "export " prefix.
func ReadDotenv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		vals[strings.TrimSpace(k)] = v
	}
	return vals, sc.Err()
}
