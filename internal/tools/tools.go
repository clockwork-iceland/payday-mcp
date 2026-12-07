// Package tools exposes the Payday API as MCP tools.
package tools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/clockwork-iceland/payday-mcp/internal/payday"
)

// Options controls which tools are registered.
type Options struct {
	// WorkflowDir opts into the guarded-only write lane. Empty preserves legacy behavior.
	WorkflowDir string
	ReadOnly    bool
	// PDFDir is where downloaded invoice PDFs go when the caller gives no path.
	PDFDir string
	// Today returns the current date; overridable for tests.
	Today func() time.Time
}

type deps struct {
	c     *payday.Client
	opts  Options
	issue issueState
}

const Instructions = `Payday (payday.is) is an Icelandic accounting and invoicing system. These tools act on the user's real books.

Rules:
- Creating, sending, cancelling or marking invoices paid has real financial and legal effect. Before any write tool, state exactly what will be created/changed (customer, amounts, currency, VAT, dates, recipients) and get the user's explicit confirmation.
- Create invoices as drafts by default (payday_create_invoice mode "draft"), show them to the user (payday_download_invoice_pdf), and only issue/email them when the user says so (payday_issue_draft_invoice).
- Never try to send a draft by updating its status: Payday may mark it settled/paid instead. Use payday_issue_draft_invoice.
- Amounts on lines are in the invoice currency. VAT rates are 0, 11 or 24 (see payday_list_vat_rates). Foreign B2B services are usually 0% with a reverse-charge note in the description.
- The invoice "description" is printed on the PDF under the totals; customer "invoiceNotes" are not. Put payment details or VAT notes in the description.
- Invoice numbers are assigned a few seconds after an invoice is issued; re-fetch the invoice to see the number.
- Dates are YYYY-MM-DD.`

// Register adds all Payday tools to the server.
func Register(s *mcp.Server, c *payday.Client, opts Options) {
	if opts.Today == nil {
		opts.Today = time.Now
	}
	d := &deps{c: c, opts: opts}
	if opts.WorkflowDir != "" {
		// In the opted-in process, raw writes cannot bypass the workflow.
		legacy := &deps{c: c, opts: opts}
		legacy.opts.ReadOnly = true
		registerReference(s, legacy)
		registerCustomers(s, legacy)
		registerInvoices(s, legacy)
		registerRecurring(s, legacy)
		registerWorkflow(s, d)
		return
	}
	registerReference(s, d)
	registerCustomers(s, d)
	registerInvoices(s, d)
	registerRecurring(s, d)
}

func boolPtr(b bool) *bool { return &b }

func addRead[In any](s *mcp.Server, name, title, desc string, h mcp.ToolHandlerFor[In, any]) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: boolPtr(true)},
	}, h)
}

type writeKind int

const (
	additive writeKind = iota
	idempotentUpdate
	destructive
)

func addWrite[In any](s *mcp.Server, d *deps, kind writeKind, name, title, desc string, h mcp.ToolHandlerFor[In, any]) {
	if d.opts.ReadOnly {
		return
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: &mcp.ToolAnnotations{
			Title:           title,
			DestructiveHint: boolPtr(kind == destructive),
			IdempotentHint:  kind == idempotentUpdate,
			OpenWorldHint:   boolPtr(true),
		},
	}, h)
}

// result renders v as pretty JSON text.
func result(v any) (*mcp.CallToolResult, any, error) {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(buf)}}}, nil, nil
}

// rawResult re-indents a raw Payday JSON response.
func rawResult(raw []byte) (*mcp.CallToolResult, any, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil, nil
	}
	return result(v)
}

func textResult(format string, args ...any) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}, nil, nil
}

// Paging is embedded in list tool inputs.
type Paging struct {
	Page    int `json:"page,omitempty" jsonschema:"page number, starting at 1 (default 1)"`
	PerPage int `json:"perPage,omitempty" jsonschema:"results per page (default 50, max 100)"`
}

func (p Paging) query() url.Values {
	page, per := p.Page, p.PerPage
	if page < 1 {
		page = 1
	}
	if per < 1 {
		per = 50
	}
	if per > 100 {
		per = 100
	}
	return url.Values{"page": {strconv.Itoa(page)}, "perpage": {strconv.Itoa(per)}}
}

func pathID(id string) string { return url.PathEscape(id) }

// day trims a Payday timestamp ("2026-10-01T00:00:00Z") to a date.
func day(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

func validDate(field, v string) error {
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return fmt.Errorf("%s must be YYYY-MM-DD, got %q", field, v)
	}
	return nil
}

func addDays(date string, n int) string {
	t, _ := time.Parse("2006-01-02", date)
	return t.AddDate(0, 0, n).Format("2006-01-02")
}
