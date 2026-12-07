// Command payday-mcp is an MCP server (stdio) that lets an AI assistant work with Payday.is.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/term"

	"github.com/clockwork-iceland/payday-mcp/internal/config"
	"github.com/clockwork-iceland/payday-mcp/internal/payday"
	"github.com/clockwork-iceland/payday-mcp/internal/register"
	"github.com/clockwork-iceland/payday-mcp/internal/setup"
	"github.com/clockwork-iceland/payday-mcp/internal/tools"
)

var version = "dev"

const usage = `payday-mcp: an MCP server for Payday.is

Usage:
  payday-mcp                 run the MCP server on stdio (what your AI client starts)
  payday-mcp setup [--test]  save and check Payday API credentials, then add the
                             server to Claude Code, Claude Desktop, Codex and Hermes
  payday-mcp register        (re)add the server to those apps without new credentials
  payday-mcp unregister      remove it from those apps
  payday-mcp install         copy this binary to its private location (to update)

Run "payday-mcp <command> --help" for options.
  payday-mcp --version

Credentials come from the environment or the file written by setup.
See https://github.com/clockwork-iceland/payday-mcp
`

func runSetup(args []string) {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	test := fs.Bool("test", false, "configure Payday sandbox credentials")
	file := fs.String("file", "", "credentials file to write (default: $PAYDAY_ENV_FILE, else "+defaultFileHint()+")")
	fs.Parse(args)

	path := *file
	if path == "" {
		path = os.Getenv("PAYDAY_ENV_FILE")
	}
	if path == "" {
		p, err := config.DefaultEnvFile()
		if err != nil {
			fmt.Fprintf(os.Stderr, "no user config directory (%v); pass --file\n", err)
			os.Exit(1)
		}
		path = p
	}
	exe := selfPath()
	// Run through npx, this binary lives in npx's cache, and registering
	// `npx -y payday-mcp` would let a project in the client's working directory
	// substitute its own payday-mcp. Install a private copy and register that.
	if os.Getenv("PAYDAY_MCP_VIA_NPX") == "1" {
		exe = installSelf(exe)
	}
	opts := setup.Options{Test: *test, Path: path, Executable: exe, Clients: register.Clients(register.DefaultEnv(term.IsTerminal(int(os.Stdin.Fd()))))}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		opts.ReadSecret = func() (string, error) {
			b, err := term.ReadPassword(fd)
			return string(b), err
		}
	}
	if err := setup.Run(context.Background(), os.Stdin, os.Stdout, opts); err != nil {
		fmt.Fprintln(os.Stderr, "\nError:", err)
		os.Exit(1)
	}
}

func runInstall(args []string) {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	fs.Parse(args)
	exe := installSelf(selfPath())
	fmt.Printf("Installed %s\n\nApps registered by setup already point here; restart them to use this version.\nNot set up yet? Run: %s setup\n", exe, exe)
}

func runRegister(args []string, remove bool) {
	name := "register"
	if remove {
		name = "unregister"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	test := fs.Bool("test", false, "the sandbox server (payday-test) instead of production (payday)")
	readOnly := fs.String("read-only", "", "true or false (default: true for production, false for --test)")
	only := fs.String("client", "", "comma-separated subset: claude-code, claude-desktop, codex, hermes (default: all found)")
	fs.Parse(args)

	exe := selfPath()
	if os.Getenv("PAYDAY_MCP_VIA_NPX") == "1" {
		exe = installSelf(exe) // never register the npx cache path
	}
	ro := !*test
	switch *readOnly {
	case "":
	case "true", "yes", "1":
		ro = true
	case "false", "no", "0":
		ro = false
	default:
		fmt.Fprintln(os.Stderr, "--read-only must be true or false")
		os.Exit(2)
	}
	srv := setup.ServerFor(exe, *test, ro)

	clients := register.Clients(register.DefaultEnv(term.IsTerminal(int(os.Stdin.Fd()))))
	if *only != "" {
		want := map[string]bool{}
		for _, id := range strings.Split(*only, ",") {
			want[strings.TrimSpace(id)] = true
		}
		var picked []register.Client
		for _, c := range clients {
			if want[c.ID()] {
				picked = append(picked, c)
				delete(want, c.ID())
			}
		}
		for id := range want {
			fmt.Fprintf(os.Stderr, "unknown client %q (use claude-code, claude-desktop, codex, hermes)\n", id)
			os.Exit(2)
		}
		clients = picked
	}

	ctx := context.Background()
	if remove {
		for _, c := range clients {
			if !c.Detect() {
				continue
			}
			if err := c.Unregister(ctx, srv.Name); err != nil {
				fmt.Printf("  ✗ %s: %v\n", c.Label(), err)
			} else {
				fmt.Printf("  ✓ %s: removed %q\n", c.Label(), srv.Name)
			}
		}
		return
	}
	mode := "read-only"
	if !ro {
		mode = "read and write"
	}
	fmt.Printf("Registering %q (%s) → %s\n", srv.Name, mode, exe)
	setup.Connect(ctx, os.Stdout, srv, clients, func(string, bool) bool { return true })
}

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot locate this executable:", err)
		os.Exit(1)
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe
}

// installSelf copies exe next to the credentials file, e.g.
// ~/.config/payday-mcp/bin/payday-mcp, and returns the installed path.
func installSelf(exe string) string {
	cfg, err := config.DefaultEnvFile()
	if err != nil {
		fmt.Fprintf(os.Stderr, "no user config directory: %v\n", err)
		os.Exit(1)
	}
	dst, err := setup.Install(exe, filepath.Join(filepath.Dir(cfg), "bin"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "installing payday-mcp:", err)
		os.Exit(1)
	}
	return dst
}

func defaultFileHint() string {
	if p, err := config.DefaultEnvFile(); err == nil {
		return p
	}
	return "the user config directory"
}

func main() {
	log.SetOutput(os.Stderr) // stdout carries the MCP protocol
	log.SetPrefix("payday-mcp: ")

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-v", "--version", "version":
			fmt.Println(version)
			return
		case "-h", "--help", "help":
			fmt.Print(usage)
			return
		case "setup":
			runSetup(os.Args[2:])
			return
		case "install":
			runInstall(os.Args[2:])
			return
		case "register":
			runRegister(os.Args[2:], false)
			return
		case "unregister":
			runRegister(os.Args[2:], true)
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
			os.Exit(2)
		}
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	client := payday.New(cfg.BaseURL, cfg.ClientID, cfg.ClientSecret)

	instructions := tools.Instructions
	if cfg.Env == "test" {
		instructions = "Connected to the Payday SANDBOX (test data).\n\n" + instructions
	}
	if cfg.ReadOnly {
		instructions = "Read-only mode: write tools are disabled.\n\n" + instructions
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "payday", Title: "Payday.is", Version: version},
		&mcp.ServerOptions{Instructions: instructions})
	tools.Register(server, client, tools.Options{ReadOnly: cfg.ReadOnly, PDFDir: os.Getenv("PAYDAY_PDF_DIR"), WorkflowDir: os.Getenv("PAYDAY_WORKFLOW_DIR")})

	log.Printf("serving %s (%s), read-only=%v", cfg.Env, cfg.BaseURL, cfg.ReadOnly)
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
