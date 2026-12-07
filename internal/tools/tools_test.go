package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/clockwork-iceland/payday-mcp/internal/payday"
)

type call struct {
	Method, Path, Query string
	Body                map[string]any
}

// fakePayday records requests and answers from a route table keyed by "METHOD /path".
type fakePayday struct {
	mu     sync.Mutex
	calls  []call
	routes map[string]string
}

func (f *fakePayday) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/auth/token" {
		w.Write([]byte(`{"accessToken":"tok"}`))
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.calls = append(f.calls, call{r.Method, r.URL.Path, r.URL.RawQuery, body})
	f.mu.Unlock()
	resp, ok := f.routes[r.Method+" "+r.URL.Path]
	if !ok {
		http.Error(w, "no route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		return
	}
	if resp == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasPrefix(resp, "HTTP 5") { // e.g. "HTTP 502": a server error with no body
		code, _ := strconv.Atoi(strings.TrimPrefix(resp, "HTTP "))
		w.WriteHeader(code)
		return
	}
	w.Write([]byte(resp))
}

func (f *fakePayday) find(method, path string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func connect(t *testing.T, fake *fakePayday, opts Options) *mcp.ClientSession {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	if opts.Today == nil {
		opts.Today = func() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) }
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "payday"}, nil)
	Register(server, payday.New(srv.URL, "id", "secret"), opts)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError
}

func toolNames(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		m[tool.Name] = tool
	}
	return m
}

func TestReadOnlyHidesWriteTools(t *testing.T) {
	all := toolNames(t, connect(t, &fakePayday{}, Options{}))
	ro := toolNames(t, connect(t, &fakePayday{}, Options{ReadOnly: true}))
	if _, ok := all["payday_issue_draft_invoice"]; !ok {
		t.Fatal("write tools missing in normal mode")
	}
	if len(ro) == 0 || len(ro) >= len(all) {
		t.Fatalf("read-only has %d tools, normal %d", len(ro), len(all))
	}
	for name, tool := range ro {
		if !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s exposed in read-only mode but not marked read-only", name)
		}
	}
}

func TestCreateInvoiceDefaultsToDraft(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{"POST /invoices": `{"id":"new","status":"DRAFT"}`}}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_create_invoice", map[string]any{
		"customerId": "cust", "currency": "eur",
		"lines": []map[string]any{{"description": "Retainer", "quantity": 1, "unitPriceExcludingVat": 3000, "vatPercentage": 0}},
	})
	if isErr {
		t.Fatal(out)
	}
	posts := fake.find("POST", "/invoices")
	if len(posts) != 1 {
		t.Fatalf("got %d POSTs", len(posts))
	}
	b := posts[0].Body
	want := map[string]any{"status": "DRAFT", "sendEmail": false, "invoiceDate": "2026-10-01", "dueDate": "2026-10-15",
		"finalDueDate": "2026-10-15", "currencyCode": "EUR"}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}
	line := b["lines"].([]any)[0].(map[string]any)
	if line["discountPercentage"] != 0.0 || line["unitPriceExcludingVat"] != 3000.0 {
		t.Errorf("bad line %v", line)
	}
}

func TestCreateInvoiceValidates(t *testing.T) {
	fake := &fakePayday{}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_create_invoice", map[string]any{
		"customerId": "cust",
		"lines":      []map[string]any{{"description": "x", "quantity": 1, "unitPriceExcludingVat": 1, "vatPercentage": 20}},
	})
	if !isErr || !strings.Contains(out, "vatPercentage") {
		t.Fatalf("expected VAT validation error, got %q", out)
	}
	if len(fake.find("POST", "/invoices")) != 0 {
		t.Fatal("invalid invoice was sent to Payday")
	}
}

const eurDraft = `{"id":"draft1","status":"DRAFT","number":null,"customer":{"id":"cust"},"payor":{"id":"cust"},
 "description":"Reverse charge","reference":"Retainer","invoiceDate":"2026-10-01T00:00:00Z","dueDate":"2026-10-15T00:00:00Z",
 "finalDueDate":"2026-10-15T00:00:00Z","currencyCode":"EUR","createClaim":false,"createElectronicInvoice":false,
 "lines":[{"description":"Retainer","comment":"Oct","quantity":1.0,"unitPriceExcludingVat":null,
   "foreignUnitPriceExcludingVat":3000.0,"vatPercentage":0.0,"discountPercentage":0.0,"sku":null,"productId":null}]}`

func TestIssueDraftRecreatesThenDeletes(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{
		"GET /invoices/draft1": eurDraft,
		"POST /invoices":       `{"id":"22222222-2222-4222-8222-000000000001","status":"SENT","number":null}`,
		"GET /invoices/22222222-2222-4222-8222-000000000001": `{"id":"22222222-2222-4222-8222-000000000001","status":"SENT"}`,
		"DELETE /invoices/draft1":                            "",
	}}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": true})
	if isErr {
		t.Fatal(out)
	}
	if len(fake.find("PUT", "/invoices/draft1")) != 0 {
		t.Fatal("must never PUT a draft to SENT (Payday can settle it instead)")
	}
	posts := fake.find("POST", "/invoices")
	if len(posts) != 1 {
		t.Fatalf("got %d POSTs", len(posts))
	}
	b := posts[0].Body
	if _, has := b["status"]; has || b["sendEmail"] != true || b["description"] != "Reverse charge" || b["currencyCode"] != "EUR" {
		t.Errorf("bad issue payload %v", b)
	}
	if _, has := b["payor"]; has {
		t.Error("payor equal to customer should be omitted")
	}
	line := b["lines"].([]any)[0].(map[string]any)
	if line["unitPriceExcludingVat"] != 3000.0 || line["comment"] != "Oct" {
		t.Errorf("foreign price not carried over: %v", line)
	}
	if len(fake.find("DELETE", "/invoices/draft1")) != 1 {
		t.Error("draft not deleted")
	}
	if !strings.Contains(out, "22222222-2222-4222-8222-000000000001") {
		t.Errorf("result missing new id: %s", out)
	}
}

func TestIssueDraftRefusesIssuedInvoice(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{
		"GET /invoices/inv1": strings.Replace(eurDraft, `"status":"DRAFT"`, `"status":"SENT"`, 1),
	}}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "inv1", "sendEmail": true})
	if !isErr || !strings.Contains(out, "not DRAFT") {
		t.Fatalf("expected refusal, got %q", out)
	}
	if len(fake.find("POST", "/invoices")) != 0 {
		t.Fatal("issued invoice was duplicated")
	}
}

func TestIssueDraftKeepsDraftWhenPostFails(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{"GET /invoices/draft1": eurDraft}} // POST → 404
	cs := connect(t, fake, Options{})
	if _, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false}); !isErr {
		t.Fatal("expected error")
	}
	if len(fake.find("DELETE", "/invoices/draft1")) != 0 {
		t.Fatal("draft deleted although issuing failed")
	}
}

func TestUpdateRecurringOnlyChangesGivenFields(t *testing.T) {
	recurring := `{"id":"r1","active":false,"customer":{"id":"cust"},"intervalType":"MONTHLY","numberOfOccurrencesLeft":null,
	 "nextInvoiceDate":"2026-11-01T00:00:00Z","dueDateDaysAfter":14,"dueDateType":"DAYSLATER","finalDueDateDaysAfter":14,
	 "finalDueDateType":"DAYSLATER","reference":"Retainer","description":"Reverse charge","sendEmail":true,"currencyCode":"EUR",
	 "createClaim":false,"createElectronicInvoice":false,
	 "lines":[{"description":"Retainer","quantity":1.0,"unitPriceExcludingVat":null,"foreignUnitPriceExcludingVat":3000.0,"vatPercentage":0.0,"discountPercentage":0.0}]}`
	fake := &fakePayday{routes: map[string]string{
		"GET /recurring/invoices/r1": recurring,
		"PUT /recurring/invoices/r1": `{"id":"r1","active":true}`,
	}}
	cs := connect(t, fake, Options{})
	if out, isErr := callTool(t, cs, "payday_update_recurring_invoice", map[string]any{"id": "r1", "active": true}); isErr {
		t.Fatal(out)
	}
	b := fake.find("PUT", "/recurring/invoices/r1")[0].Body
	if b["active"] != true || b["sendEmail"] != true || b["nextInvoiceDate"] != "2026-11-01" || b["currencyCode"] != "EUR" {
		t.Errorf("bad payload %v", b)
	}
	if line := b["lines"].([]any)[0].(map[string]any); line["unitPriceExcludingVat"] != 3000.0 {
		t.Errorf("line price lost: %v", line)
	}
}

func TestListInvoicesShowsForeignTotals(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{"GET /invoices/": `{"invoices":[{"id":"i","number":40,"status":"SENT",
	 "customer":{"name":"Acme Ltd"},"invoiceDate":"2026-10-01T00:00:00Z","dueDate":"2026-10-15T00:00:00Z","paidDate":null,
	 "currencyCode":"EUR","amountIncludingVat":412680.0,"foreignAmountIncludingVat":3000.0}],"total":1,"page":1,"pages":1}`}}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_list_invoices", map[string]any{"query": "Acme"})
	if isErr {
		t.Fatal(out)
	}
	if !strings.Contains(out, `"totalIncludingVat": 3000`) || !strings.Contains(out, `"invoiceDate": "2026-10-01"`) {
		t.Errorf("unexpected output %s", out)
	}
	if q := fake.find("GET", "/invoices/")[0].Query; !strings.Contains(q, "query=Acme") {
		t.Errorf("query not forwarded: %s", q)
	}
}
