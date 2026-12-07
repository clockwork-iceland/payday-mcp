//go:build unix

package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestWorkflowSchemaAndStructuredResult(t *testing.T) {
	f := fixture(t, false)
	tool := toolNames(t, f.cs)["payday_invoice_workflow"]
	if tool.InputSchema == nil || tool.OutputSchema == nil {
		t.Fatal("missing predefined schema")
	}
	res, e := f.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool.Name, Arguments: workflowArgs{Action: "prepare", RequestID: "mock-request-1", Invoice: &f.input}})
	if e != nil || res.IsError || res.StructuredContent == nil {
		t.Fatalf("missing structured output: %v %+v", e, res)
	}
	// Explicit export only; normal tests never alter tracked files.
	if dir := os.Getenv("PAYDAY_WORKFLOW_SCHEMA_EXPORT"); dir != "" {
		for name, v := range map[string]any{"input": tool.InputSchema, "output": tool.OutputSchema} {
			b, e := json.MarshalIndent(v, "", "  ")
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(dir, name+".schema.json"), append(b, '\n'), 0644); e != nil {
				t.Fatal(e)
			}
		}
	}
}
func TestWorkflowFilesystemGates(t *testing.T) {
	for _, what := range []string{"public_policy", "corrupt_journal", "public_directory", "locked", "symlink_policy"} {
		t.Run(what, func(t *testing.T) {
			f := fixture(t, false)
			switch what {
			case "public_policy":
				if e := os.Chmod(filepath.Join(f.dir, "policy.json"), 0644); e != nil {
					t.Fatal(e)
				}
			case "corrupt_journal":
				if e := os.WriteFile(filepath.Join(f.dir, "mock-request-1.json"), []byte(`{}`), 0600); e != nil {
					t.Fatal(e)
				}
			case "public_directory":
				if e := os.Chmod(f.dir, 0755); e != nil {
					t.Fatal(e)
				}
			case "locked":
				lock, e := os.OpenFile(filepath.Join(f.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
				if e != nil {
					t.Fatal(e)
				}
				defer lock.Close()
				if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); e != nil {
					t.Fatal(e)
				}
				defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			case "symlink_policy":
				p := filepath.Join(f.dir, "policy.json")
				if e := os.Rename(p, p+".original"); e != nil {
					t.Fatal(e)
				}
				if e := os.Symlink(p+".original", p); e != nil {
					t.Fatal(e)
				}
			}
			f.call(t, workflowArgs{Action: "prepare", RequestID: "mock-request-1", Invoice: &f.input}, true)
			if len(f.fake.find("POST", "/invoices")) != 0 {
				t.Fatal("filesystem gate allowed write")
			}
		})
	}
}
func TestWorkflowForeignPriceNeverFallsBackToISK(t *testing.T) {
	f := fixture(t, true)
	f.input.Currency = "EUR"
	f.prepare(t)
	key := "GET /invoices/" + wfDraft
	f.fake.routes[key] = strings.Replace(f.fake.routes[key], `"currencyCode":"ISK"`, `"currencyCode":"EUR"`, 1)
	// ISK-converted price alone must not be taken as the EUR price.
	f.call(t, workflowArgs{Action: "review", RequestID: "mock-request-1"}, true)
	f.fake.routes[key] = strings.Replace(f.fake.routes[key], `"unitPriceExcludingVat":100`, `"unitPriceExcludingVat":13669,"foreignUnitPriceExcludingVat":100`, 1)
	r := f.call(t, workflowArgs{Action: "review", RequestID: "mock-request-1"}, false)
	if r.State != "review_ready" {
		t.Fatal(r.State)
	}
}
func TestWorkflowForeignOptionalVATIdentity(t *testing.T) {
	f := fixture(t, true)
	f.customer.ForeignSSN = ""
	cp := f.policy.Customers[wfCustomer]
	cp.ForeignSSN = ""
	f.policy.Customers[wfCustomer] = cp
	f.sync(t)
	f.prepare(t)
}
func TestWorkflowNoReceiptEvidenceCannotBeSuppliedByCaller(t *testing.T) {
	f := fixture(t, false)
	_, bad := callTool(t, f.cs, "payday_invoice_workflow", map[string]any{"action": "review", "requestId": "mock-request-1", "channels": map[string]any{"email": map[string]any{"status": "verified", "evidence": []string{"invented"}}}})
	if !bad {
		t.Fatal("client receipt injection accepted")
	}
}
