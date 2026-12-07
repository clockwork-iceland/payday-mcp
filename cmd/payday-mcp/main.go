// Command payday-mcp is an MCP server (stdio) that lets an AI assistant work with Payday.is.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/clockwork-iceland/payday-mcp/internal/config"
	"github.com/clockwork-iceland/payday-mcp/internal/payday"
	"github.com/clockwork-iceland/payday-mcp/internal/tools"
)

var version = "dev"

func main() {
	log.SetOutput(os.Stderr) // stdout carries the MCP protocol
	log.SetPrefix("payday-mcp: ")

	if len(os.Args) > 1 && (os.Args[1] == "-v" || os.Args[1] == "--version") {
		fmt.Println(version)
		return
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
