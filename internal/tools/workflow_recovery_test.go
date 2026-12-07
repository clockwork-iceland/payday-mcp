package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Disk corruption must not silently change what an existing approval authorizes.
func TestWorkflowApprovalRechecksJournalBinding(t *testing.T) {
	for _, change := range []string{"customer", "email_flag", "xml_flag", "claim_flag"} {
		t.Run(change, func(t *testing.T) {
			f := fixture(t, false)
			approved := f.review(t)
			path := filepath.Join(f.dir, approved.RequestID+".json")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var r workflowRecord
			if err = json.Unmarshal(b, &r); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "customer":
				r.Payload["customer"] = map[string]any{"id": wfIssued}
			case "email_flag":
				r.Payload["sendEmail"] = false
			case "xml_flag":
				r.Payload["createElectronicInvoice"] = false
			case "claim_flag":
				r.Payload["createClaim"] = false
			}
			if err = workflowSave(path, r); err != nil {
				t.Fatal(err)
			}
			f.call(t, executeArgs(approved), true)
			if len(f.fake.find("POST", "/invoices")) != 1 {
				t.Fatal("altered approved payload issued")
			}
		})
	}
}

func TestWorkflowDraftResponseIsNotIssueAcknowledgement(t *testing.T) {
	f := fixture(t, false)
	r := f.review(t)
	f.fake.routes["POST /invoices"] = `{"id":"` + wfIssued + `","status":"DRAFT"}`
	r = f.call(t, executeArgs(r), false)
	if r.State != "issue_unknown" || r.Complete {
		t.Fatalf("draft response accepted as issued: %+v", r)
	}
	f.call(t, executeArgs(r), false)
	if len(f.fake.find("POST", "/invoices")) != 2 {
		t.Fatal("unexpected write replay")
	}
}
