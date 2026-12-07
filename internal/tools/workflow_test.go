package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MOCKED HTTP/MCP TESTS ONLY: no real invoices, recipients or finance writes.
const wfCustomer = "11111111-1111-4111-8111-111111111111"
const wfCompany = "22222222-2222-4222-8222-222222222222"
const wfDraft = "33333333-3333-4333-8333-333333333333"
const wfIssued = "44444444-4444-4444-8444-444444444444"

type workflowFixture struct {
	dir      string
	fake     *fakePayday
	cs       *mcp.ClientSession
	input    workflowInput
	policy   workflowPolicy
	customer workflowCustomer
}

func fixture(t *testing.T, foreign bool) *workflowFixture {
	t.Helper()
	c := workflowCustomer{ID: wfCustomer, Name: "MOCK Billing Customer", SSN: "1234567890", Country: "IS", Email: "billing@example.invalid", XML: true}
	cp := workflowCustomerPolicy{Name: c.Name, SSN: c.SSN, Country: c.Country, Emails: []string{c.Email}, VerificationReference: "MOCK independently confirmed billing instructions", XMLCapable: boolPtr(true), ClaimCapable: boolPtr(true)}
	if foreign {
		c.SSN = ""
		c.Country = "GB"
		c.ForeignSSN = "MOCK-VAT-123"
		c.XML = false
		cp.SSN = ""
		cp.Country = c.Country
		cp.ForeignSSN = c.ForeignSSN
		cp.XMLCapable = boolPtr(false)
		cp.ClaimCapable = boolPtr(false)
	}
	f := &workflowFixture{dir: t.TempDir(), customer: c, policy: workflowPolicy{CompanyID: wfCompany, Customers: map[string]workflowCustomerPolicy{wfCustomer: cp}}}
	// t.TempDir inherits a private parent but its mode is not guaranteed 0700.
	if err := os.Chmod(f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	price := 100.0
	f.input = workflowInput{CustomerID: wfCustomer, Lines: []LineInput{{Description: "MOCK service", Quantity: 1, UnitPriceExcludingVat: &price, VatPercentage: 24}}, InvoiceDate: "2026-10-01", Currency: "ISK", Reference: "MOCK-ONLY"}
	f.fake = &fakePayday{routes: map[string]string{
		"GET /companies/me":                 `{"id":"` + wfCompany + `"}`,
		"GET /general/vat":                  `[0,11,24]`,
		"GET /general/currency":             `[{"code":"ISK"},{"code":"EUR"}]`,
		"POST /invoices":                    `{"id":"` + wfDraft + `","status":"DRAFT"}`,
		"GET /invoices/" + wfDraft:          `{"id":"` + wfDraft + `","status":"DRAFT","customer":{"id":"` + wfCustomer + `"},"currencyCode":"ISK","invoiceDate":"2026-10-01","dueDate":"2026-10-15","finalDueDate":"2026-10-15","reference":"MOCK-ONLY","lines":[{"description":"MOCK service","quantity":1,"unitPriceExcludingVat":100,"vatPercentage":24}]}`,
		"GET /invoices/" + wfDraft + "/pdf": "%PDF-1.7\nMOCK TEST PDF, not a live invoice",
	}}
	f.sync(t)
	f.cs = connect(t, f.fake, Options{WorkflowDir: f.dir})
	return f
}
func (f *workflowFixture) sync(t *testing.T) {
	t.Helper()
	b, _ := json.Marshal(f.customer)
	f.fake.routes["GET /customers/"+wfCustomer] = string(b)
	if err := workflowSave(filepath.Join(f.dir, "policy.json"), f.policy); err != nil {
		t.Fatal(err)
	}
}
func (f *workflowFixture) call(t *testing.T, a workflowArgs, wantError bool) workflowRecord {
	t.Helper()
	out, bad := callTool(t, f.cs, "payday_invoice_workflow", a)
	if bad != wantError {
		t.Fatalf("error=%v want=%v: %s", bad, wantError, out)
	}
	var r workflowRecord
	if !bad {
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
	}
	return r
}
func (f *workflowFixture) prepare(t *testing.T) workflowRecord {
	return f.call(t, workflowArgs{Action: "prepare", RequestID: "mock-request-1", Invoice: &f.input}, false)
}
func (f *workflowFixture) review(t *testing.T) workflowRecord {
	f.prepare(t)
	return f.call(t, workflowArgs{Action: "review", RequestID: "mock-request-1"}, false)
}
func executeArgs(r workflowRecord) workflowArgs {
	return workflowArgs{Action: "execute", RequestID: r.RequestID, Approval: "ISSUE AND SEND " + r.ReviewHash}
}

func TestWorkflowOptIn(t *testing.T) {
	if toolNames(t, connect(t, &fakePayday{}, Options{}))["payday_invoice_workflow"] != nil {
		t.Fatal("enabled by default")
	}
	names := toolNames(t, connect(t, &fakePayday{}, Options{WorkflowDir: t.TempDir()}))
	if names["payday_invoice_workflow"] == nil || names["payday_create_invoice"] != nil || names["payday_issue_draft_invoice"] != nil || names["payday_update_customer"] != nil || names["payday_resend_invoice_email"] != nil {
		t.Fatal("raw bypass exposed")
	}
	ro := toolNames(t, connect(t, &fakePayday{}, Options{WorkflowDir: t.TempDir(), ReadOnly: true}))
	if ro["payday_invoice_workflow"] != nil {
		t.Fatal("write lane in read-only mode")
	}
}
func TestWorkflowMissingPolicyFailsClosed(t *testing.T) {
	cs := connect(t, &fakePayday{}, Options{WorkflowDir: t.TempDir()})
	_, bad := callTool(t, cs, "payday_invoice_workflow", map[string]any{"requestId": "example-1", "action": "prepare", "invoice": map[string]any{"customerId": wfCustomer, "lines": []any{}}})
	if !bad {
		t.Fatal("missing policy accepted")
	}
}
func TestWorkflowPolicyGates(t *testing.T) {
	cases := []string{"missing_email", "unverified_email", "wrong_recipient", "header_injection", "domestic_no_xml", "domestic_no_claim", "xml_setting_off", "missing_capability", "wrong_identity", "wrong_company", "archived", "foreign_missing_email", "foreign_missing_identity"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			foreign := strings.HasPrefix(name, "foreign_")
			f := fixture(t, foreign)
			cp := f.policy.Customers[wfCustomer]
			switch name {
			case "missing_email", "foreign_missing_email":
				f.customer.Email = ""
			case "unverified_email":
				cp.VerificationReference = ""
			case "wrong_recipient":
				f.customer.Email = "other@example.invalid"
			case "header_injection":
				f.customer.Email = "billing@example.invalid\r\nBcc:other@example.invalid"
			case "domestic_no_xml":
				cp.XMLCapable = boolPtr(false)
			case "domestic_no_claim":
				cp.ClaimCapable = boolPtr(false)
			case "xml_setting_off":
				f.customer.XML = false
			case "missing_capability":
				cp.XMLCapable = nil
			case "wrong_identity":
				f.customer.Name = "Wrong customer"
			case "wrong_company":
				f.fake.routes["GET /companies/me"] = `{"id":"` + wfIssued + `"}`
			case "archived":
				f.customer.Archived = true
			case "foreign_missing_identity":
				f.customer.Name = ""
			}
			f.policy.Customers[wfCustomer] = cp
			f.sync(t)
			f.call(t, workflowArgs{Action: "prepare", RequestID: "mock-request-1", Invoice: &f.input}, true)
			if len(f.fake.find("POST", "/invoices")) != 0 {
				t.Fatal("preflight gate allowed write")
			}
		})
	}
}
func TestWorkflowDraftReviewAndExactApproval(t *testing.T) {
	f := fixture(t, false)
	r := f.review(t)
	if r.State != "review_ready" || r.ReviewHash == "" || r.PDFPath == "" || r.Complete {
		t.Fatalf("bad review %+v", r)
	}
	b := f.fake.find("POST", "/invoices")[0].Body
	for _, key := range []string{"sendEmail", "createElectronicInvoice", "createClaim"} {
		if b[key] != false {
			t.Fatal("draft side effect", key, b)
		}
	}
	if b["status"] != "DRAFT" || r.Payload["sendEmail"] != true || r.Payload["createClaim"] != true || r.Payload["createElectronicInvoice"] != true {
		t.Fatal("policy flags not server owned")
	}
	for _, approval := range []string{"", "yes", "ISSUE AND SEND wrong"} {
		a := executeArgs(r)
		a.Approval = approval
		f.call(t, a, true)
	}
	f.fake.routes["POST /invoices"] = `{"id":"` + wfIssued + `","status":"SENT","sentDate":"2026-10-01","createElectronicInvoice":true,"createClaim":true}`
	r = f.call(t, executeArgs(r), false)
	if r.State != "delivery_unverified" || r.IssuedID != wfIssued || r.DraftID != wfDraft || r.Complete {
		t.Fatalf("false success %+v", r)
	}
	for _, channel := range r.Channels {
		if !channel.Required || channel.Status != "unknown" || len(channel.Evidence) == 0 {
			t.Fatal(channel)
		}
	}
	if len(f.fake.find("DELETE", "/invoices/"+wfDraft)) != 0 {
		t.Fatal("draft deleted")
	}
	// Durable retry fence survives a fresh MCP connection/process-equivalent deps.
	f.cs = connect(t, f.fake, Options{WorkflowDir: f.dir})
	f.call(t, executeArgs(r), false)
	if len(f.fake.find("POST", "/invoices")) != 2 {
		t.Fatal("duplicate issue")
	}
}
func TestWorkflowForeignExemptionStillRequiresEmail(t *testing.T) {
	f := fixture(t, true)
	r := f.review(t)
	if r.Payload["sendEmail"] != true || r.Payload["createClaim"] != false || r.Payload["createElectronicInvoice"] != false {
		t.Fatal("foreign channel policy")
	}
	for _, name := range []string{"xml", "bankClaim"} {
		if r.Channels[name].Required || r.Channels[name].Status != "not_applicable" {
			t.Fatal("exemption absent")
		}
	}
	if !r.Channels["email"].Required || r.Complete {
		t.Fatal("email exempted")
	}
}
func TestWorkflowAmbiguousWritesAreNeverRetried(t *testing.T) {
	for _, phase := range []string{"prepare", "issue"} {
		for _, response := range []string{"", "{malformed", `{"status":"SENT"}`} {
			t.Run(phase+response, func(t *testing.T) {
				f := fixture(t, false)
				var r workflowRecord
				if phase == "issue" {
					r = f.review(t)
				}
				f.fake.routes["POST /invoices"] = response
				if phase == "prepare" {
					r = f.prepare(t)
				} else {
					r = f.call(t, executeArgs(r), false)
				}
				if !strings.HasSuffix(r.State, "_unknown") || r.Complete {
					t.Fatal(r.State)
				}
				before := len(f.fake.find("POST", "/invoices"))
				f.cs = connect(t, f.fake, Options{WorkflowDir: f.dir})
				if phase == "prepare" {
					f.prepare(t)
				} else {
					f.call(t, executeArgs(r), false)
				}
				if len(f.fake.find("POST", "/invoices")) != before {
					t.Fatal("ambiguous write replayed")
				}
			})
		}
	}
}
func TestWorkflowCrashIntentAndDedup(t *testing.T) {
	f := fixture(t, false)
	r := f.prepare(t)
	f.prepare(t)
	if len(f.fake.find("POST", "/invoices")) != 1 {
		t.Fatal("prepare retry wrote")
	}
	f.call(t, workflowArgs{Action: "prepare", RequestID: "different-id", Invoice: &f.input}, true)
	changed := f.input
	changed.Reference = "different"
	f.call(t, workflowArgs{Action: "prepare", RequestID: r.RequestID, Invoice: &changed}, true)
	r.State = "issue_intent"
	if e := workflowSave(filepath.Join(f.dir, r.RequestID+".json"), r); e != nil {
		t.Fatal(e)
	}
	f.cs = connect(t, f.fake, Options{WorkflowDir: f.dir})
	f.call(t, executeArgs(r), false)
	if len(f.fake.find("POST", "/invoices")) != 1 {
		t.Fatal("crash intent replay")
	}
}
func TestWorkflowChangedReviewFailsClosed(t *testing.T) {
	for _, what := range []string{"customer", "policy", "pdf", "draft_amount", "draft_status"} {
		t.Run(what, func(t *testing.T) {
			f := fixture(t, false)
			r := f.review(t)
			switch what {
			case "customer":
				f.customer.Email = "new@example.invalid"
				f.sync(t)
			case "policy":
				cp := f.policy.Customers[wfCustomer]
				cp.VerificationReference = "different verified source"
				f.policy.Customers[wfCustomer] = cp
				f.sync(t)
			case "pdf":
				f.fake.routes["GET /invoices/"+wfDraft+"/pdf"] = "%PDF-1.7 changed mock"
			case "draft_amount":
				key := "GET /invoices/" + wfDraft
				f.fake.routes[key] = strings.Replace(f.fake.routes[key], `"unitPriceExcludingVat":100`, `"unitPriceExcludingVat":200`, 1)
			case "draft_status":
				key := "GET /invoices/" + wfDraft
				f.fake.routes[key] = strings.Replace(f.fake.routes[key], "DRAFT", "SENT", 1)
			}
			f.call(t, executeArgs(r), true)
			if len(f.fake.find("POST", "/invoices")) != 1 {
				t.Fatal("stale review issued")
			}
		})
	}
}
func TestWorkflowInputContract(t *testing.T) {
	for _, what := range []string{"currency", "vat", "quantity", "both_prices", "discount", "date_order", "unsafe_id"} {
		t.Run(what, func(t *testing.T) {
			f := fixture(t, false)
			id := "mock-request-1"
			switch what {
			case "currency":
				f.input.Currency = "XYZ"
			case "vat":
				f.input.Lines[0].VatPercentage = 25
			case "quantity":
				f.input.Lines[0].Quantity = -1
			case "both_prices":
				v := 124.0
				f.input.Lines[0].UnitPriceIncludingVat = &v
			case "discount":
				f.input.Lines[0].DiscountPercentage = 101
			case "date_order":
				f.input.DueDate = "2026-09-01"
			case "unsafe_id":
				id = "../policy"
			}
			f.call(t, workflowArgs{Action: "prepare", RequestID: id, Invoice: &f.input}, true)
			if len(f.fake.find("POST", "/invoices")) != 0 {
				t.Fatal("invalid input wrote")
			}
		})
	}
}
func TestWorkflowCompletionRequiresAllReceipts(t *testing.T) {
	ch := initialChannels(true)
	for name, c := range ch {
		c.Status = "verified"
		c.Evidence = []string{"MOCK independently verified receipt"}
		ch[name] = c
	}
	if !workflowComplete(ch) {
		t.Fatal("all verified not accepted by predicate")
	}
	for _, name := range []string{"email", "xml", "bankClaim"} {
		c := ch[name]
		old := c
		for _, status := range []string{"unknown", "failed", "not_applicable"} {
			c.Status = status
			ch[name] = c
			if workflowComplete(ch) {
				t.Fatal("false complete", name, status)
			}
		}
		ch[name] = old
	}
	c := ch["email"]
	c.Evidence = nil
	ch["email"] = c
	if workflowComplete(ch) {
		t.Fatal("no evidence complete")
	}
}
func TestWorkflowMCPRejectsCallerChannelOverrides(t *testing.T) {
	f := fixture(t, false)
	b, _ := json.Marshal(f.input)
	var in map[string]any
	json.Unmarshal(b, &in)
	in["sendEmail"] = false
	_, bad := callTool(t, f.cs, "payday_invoice_workflow", map[string]any{"action": "prepare", "requestId": "mock-request-1", "invoice": in})
	if !bad {
		t.Fatal("caller supplied channel override accepted")
	}
}
