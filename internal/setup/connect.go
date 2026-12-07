package setup

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/clockwork-iceland/payday-mcp/internal/register"
)

// ServerFor describes the registration for the binary at exe.
func ServerFor(exe string, test, readOnly bool) register.Server {
	s := register.Server{Name: "payday", Command: exe, Env: map[string]string{}}
	if test {
		s.Name = "payday-test"
		s.Env["PAYDAY_ENV"] = "test"
	}
	if readOnly {
		s.Env["PAYDAY_READ_ONLY"] = "true"
	}
	return s
}

// Connect registers s with every detected client the user agrees to, and
// prints how to add it anywhere else. confirm asks a yes/no question.
func Connect(ctx context.Context, out io.Writer, s register.Server, clients []register.Client, confirm func(q string, def bool) bool) {
	var found []register.Client
	var labels []string
	for _, c := range clients {
		if c.Detect() {
			found = append(found, c)
			labels = append(labels, c.Label())
		}
	}
	connected := map[string]bool{}
	if len(found) == 0 {
		fmt.Fprintln(out, "No Claude Code, Claude Desktop, Codex or Hermes installation found.")
	} else if confirm(fmt.Sprintf("Add the %q server to %s?", s.Name, strings.Join(labels, ", ")), true) {
		for _, c := range found {
			note, err := c.Register(ctx, s)
			if err != nil {
				fmt.Fprintf(out, "  ✗ %s: %v\n", c.Label(), err)
				continue
			}
			connected[c.ID()] = true
			fmt.Fprintf(out, "  ✓ %s: %s\n", c.Label(), note)
		}
	}
	fmt.Fprintln(out)
	printManual(out, s, connected)
}

// printManual shows how to add the server by hand to clients not connected above.
func printManual(out io.Writer, s register.Server, connected map[string]bool) {
	var envFlags, codexEnv string
	for _, kv := range sortedEnv(s.Env) {
		envFlags += " -e " + kv
		codexEnv += " --env " + kv
	}
	fmt.Fprintln(out, "To add it elsewhere:")
	if !connected["claude-code"] {
		fmt.Fprintf(out, "  Claude Code:  claude mcp add %s --scope user%s -- %s\n", s.Name, envFlags, quote(s.Command))
	}
	if !connected["codex"] {
		fmt.Fprintf(out, "  Codex:        codex mcp add %s%s -- %s\n", s.Name, codexEnv, quote(s.Command))
	}
	if !connected["hermes"] {
		fmt.Fprintf(out, "  Hermes:       hermes %s\n", strings.Join(register.HermesArgs(s), " "))
	}
	fmt.Fprintln(out, "  Claude Desktop, Cursor, Windsurf and most other apps: add this to their MCP config file:")
	for _, line := range strings.Split(register.GenericJSON(s), "\n") {
		fmt.Fprintln(out, "    "+line)
	}
	fmt.Fprintln(out, "\nChange these choices any time with `payday-mcp register` (see --help).")
}

func sortedEnv(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	for i := range keys { // tiny insertion sort; avoids importing sort for 2 keys
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k + "=" + env[k]
	}
	return out
}
