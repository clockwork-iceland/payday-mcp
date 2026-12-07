// Command payday-mcp is an MCP server (stdio) that lets an AI assistant work with Payday.is.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/term"

	"github.com/clockwork-iceland/payday-mcp/internal/config"
	"github.com/clockwork-iceland/payday-mcp/internal/payday"
	"github.com/clockwork-iceland/payday-mcp/internal/setup"
	"github.com/clockwork-iceland/payday-mcp/internal/tools"
)

var version = "dev"

const usage = `payday-mcp: an MCP server for Payday.is

Usage:
  payday-mcp                 run the MCP server on stdio (what your AI client starts)
  payday-mcp setup [--test]  save and check Payday API credentials (--test: sandbox)
  payday-mcp install         copy this binary to a fixed private location (to update)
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
	opts := setup.Options{Test: *test, Path: path, Executable: exe}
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
	fmt.Printf("Installed %s\n\nIf you have not registered it yet:\n\n", exe)
	setup.PrintRegistration(os.Stdout, exe, false)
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
