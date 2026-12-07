package tools

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/clockwork-iceland/payday-mcp/internal/payday"
)

// LineInput is one invoice line as given by the caller.
type LineInput struct {
	Description           string   `json:"description" jsonschema:"line text"`
	Comment               string   `json:"comment,omitempty" jsonschema:"small print under the line"`
	Quantity              float64  `json:"quantity" jsonschema:"quantity, e.g. 1 or 7.5 (hours)"`
	UnitPriceExcludingVat *float64 `json:"unitPriceExcludingVat,omitempty" jsonschema:"unit price excluding VAT, in the invoice currency"`
	UnitPriceIncludingVat *float64 `json:"unitPriceIncludingVat,omitempty" jsonschema:"unit price including VAT; use instead of unitPriceExcludingVat"`
	VatPercentage         float64  `json:"vatPercentage" jsonschema:"VAT percent: 0, 11 or 24"`
	DiscountPercentage    float64  `json:"discountPercentage,omitempty" jsonschema:"discount percent (default 0)"`
	SKU                   string   `json:"sku,omitempty" jsonschema:"product SKU"`
	ProductID             string   `json:"productId,omitempty" jsonschema:"product id (GUID)"`
}

func (l LineInput) validate(i int) error {
	if strings.TrimSpace(l.Description) == "" {
		return fmt.Errorf("lines[%d]: description is required", i)
	}
	if l.Quantity <= 0 {
		return fmt.Errorf("lines[%d]: quantity must be greater than 0 (to credit an invoice, cancel it)", i)
	}
	if (l.UnitPriceExcludingVat == nil) == (l.UnitPriceIncludingVat == nil) {
		return fmt.Errorf("lines[%d]: give exactly one of unitPriceExcludingVat or unitPriceIncludingVat", i)
	}
	for _, p := range []*float64{l.UnitPriceExcludingVat, l.UnitPriceIncludingVat} {
		if p != nil && *p < 0 {
			return fmt.Errorf("lines[%d]: prices cannot be negative (use discountPercentage, or cancel the invoice to credit it)", i)
		}
	}
	if l.DiscountPercentage < 0 || l.DiscountPercentage > 100 {
		return fmt.Errorf("lines[%d]: discountPercentage must be between 0 and 100", i)
	}
	switch l.VatPercentage {
	case 0, 11, 24:
	default:
		return fmt.Errorf("lines[%d]: vatPercentage must be 0, 11 or 24", i)
	}
	return nil
}

func (l LineInput) payload() map[string]any {
	m := map[string]any{
		"description":        l.Description,
		"quantity":           l.Quantity,
		"vatPercentage":      l.VatPercentage,
		"discountPercentage": l.DiscountPercentage,
	}
	if l.UnitPriceExcludingVat != nil {
		m["unitPriceExcludingVat"] = *l.UnitPriceExcludingVat
	} else {
		m["unitPriceIncludingVat"] = *l.UnitPriceIncludingVat
	}
	for k, v := range map[string]string{"comment": l.Comment, "sku": l.SKU, "productId": l.ProductID} {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

func linesPayload(lines []LineInput) ([]map[string]any, error) {
	if len(lines) == 0 {
		return nil, fmt.Errorf("at least one line is required")
	}
	out := make([]map[string]any, len(lines))
	for i, l := range lines {
		if err := l.validate(i); err != nil {
			return nil, err
		}
		out[i] = l.payload()
	}
	return out, nil
}

// lineDoc is a line as Payday returns it. For non-ISK documents the price is in
// the foreign* fields and the ISK fields are null or 0.
type lineDoc struct {
	Description                  string   `json:"description"`
	Comment                      *string  `json:"comment"`
	Quantity                     float64  `json:"quantity"`
	UnitPriceExcludingVat        *float64 `json:"unitPriceExcludingVat"`
	ForeignUnitPriceExcludingVat *float64 `json:"foreignUnitPriceExcludingVat"`
	VatPercentage                float64  `json:"vatPercentage"`
	DiscountPercentage           float64  `json:"discountPercentage"`
	SKU                          *string  `json:"sku"`
	ProductID                    *string  `json:"productId"`
}

// input converts a stored line back to input form. It refuses to guess a
// price: for non-ISK documents the ISK fields hold a converted amount, so using
// them (or zero) would silently change what the customer is billed.
func (l lineDoc) input(currency string) (LineInput, error) {
	price, field := l.UnitPriceExcludingVat, "unitPriceExcludingVat"
	if currency != "" && !strings.EqualFold(currency, "ISK") {
		price, field = l.ForeignUnitPriceExcludingVat, "foreignUnitPriceExcludingVat"
	}
	if price == nil {
		return LineInput{}, fmt.Errorf("line %q has no %s in Payday's response; refusing to rebuild it with a guessed price", l.Description, field)
	}
	in := LineInput{
		Description:           l.Description,
		Quantity:              l.Quantity,
		UnitPriceExcludingVat: price,
		VatPercentage:         l.VatPercentage,
		DiscountPercentage:    l.DiscountPercentage,
	}
	if l.Comment != nil {
		in.Comment = *l.Comment
	}
	if l.SKU != nil {
		in.SKU = *l.SKU
	}
	if l.ProductID != nil {
		in.ProductID = *l.ProductID
	}
	return in, nil
}

type idDoc struct {
	ID string `json:"id"`
}

type invoiceDoc struct {
	ID                       string    `json:"id"`
	Number                   *int      `json:"number"`
	Status                   string    `json:"status"`
	Customer                 idDoc     `json:"customer"`
	Payor                    *idDoc    `json:"payor"`
	Description              *string   `json:"description"`
	Reference                *string   `json:"reference"`
	InvoiceDate              string    `json:"invoiceDate"`
	DueDate                  string    `json:"dueDate"`
	FinalDueDate             string    `json:"finalDueDate"`
	CurrencyCode             string    `json:"currencyCode"`
	CreateClaim              bool      `json:"createClaim"`
	CreateElectronicInvoice  bool      `json:"createElectronicInvoice"`
	ElectronicInvoicePartyID *string   `json:"electronicInvoicePartyId"`
	AccountingCost           *string   `json:"accountingCost"`
	Lines                    []lineDoc `json:"lines"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// invoiceSpec is everything needed to create (or rebuild) an invoice.
type invoiceSpec struct {
	CustomerID              string
	PayorID                 string
	InvoiceDate             string
	DueDate                 string
	FinalDueDate            string
	Currency                string
	Description             string
	Reference               string
	CreateClaim             bool
	CreateElectronicInvoice *bool
	AccountingCost          string
	Lines                   []LineInput
}

func specFromDoc(inv invoiceDoc) (invoiceSpec, error) {
	sp := invoiceSpec{
		CustomerID:              inv.Customer.ID,
		InvoiceDate:             day(inv.InvoiceDate),
		DueDate:                 day(inv.DueDate),
		FinalDueDate:            day(inv.FinalDueDate),
		Currency:                inv.CurrencyCode,
		Description:             str(inv.Description),
		Reference:               str(inv.Reference),
		CreateClaim:             inv.CreateClaim,
		CreateElectronicInvoice: &inv.CreateElectronicInvoice,
		AccountingCost:          str(inv.AccountingCost),
	}
	if inv.Payor != nil && inv.Payor.ID != inv.Customer.ID {
		sp.PayorID = inv.Payor.ID
	}
	for _, l := range inv.Lines {
		in, err := l.input(inv.CurrencyCode)
		if err != nil {
			return sp, err
		}
		sp.Lines = append(sp.Lines, in)
	}
	return sp, nil
}

func (sp invoiceSpec) payload() (map[string]any, error) {
	if sp.CustomerID == "" {
		return nil, fmt.Errorf("customerId is required")
	}
	for f, v := range map[string]string{"invoiceDate": sp.InvoiceDate, "dueDate": sp.DueDate, "finalDueDate": sp.FinalDueDate} {
		if err := validDate(f, v); err != nil {
			return nil, err
		}
	}
	if sp.DueDate < sp.InvoiceDate || sp.FinalDueDate < sp.DueDate {
		return nil, fmt.Errorf("dates must satisfy invoiceDate <= dueDate <= finalDueDate")
	}
	lines, err := linesPayload(sp.Lines)
	if err != nil {
		return nil, err
	}
	m := map[string]any{
		"customer":     map[string]string{"id": sp.CustomerID},
		"invoiceDate":  sp.InvoiceDate,
		"dueDate":      sp.DueDate,
		"finalDueDate": sp.FinalDueDate,
		"currencyCode": strings.ToUpper(sp.Currency),
		"createClaim":  sp.CreateClaim,
		"lines":        lines,
	}
	if sp.PayorID != "" {
		m["payor"] = map[string]string{"id": sp.PayorID}
	}
	if sp.CreateElectronicInvoice != nil {
		m["createElectronicInvoice"] = *sp.CreateElectronicInvoice
	}
	for k, v := range map[string]string{"description": sp.Description, "reference": sp.Reference, "accountingCost": sp.AccountingCost} {
		if v != "" {
			m[k] = v
		}
	}
	if len(sp.Description) > 1024 {
		return nil, fmt.Errorf("description is %d characters; Payday allows 1024", len(sp.Description))
	}
	return m, nil
}

type createInvoiceArgs struct {
	CustomerID              string      `json:"customerId" jsonschema:"customer id (GUID), from payday_list_customers"`
	Mode                    string      `json:"mode,omitempty" jsonschema:"draft (default): saved as draft, nothing booked or sent; issue: booked, not emailed; issue_and_email: booked and emailed to the customer"`
	InvoiceDate             string      `json:"invoiceDate,omitempty" jsonschema:"YYYY-MM-DD (default today)"`
	DueDate                 string      `json:"dueDate,omitempty" jsonschema:"YYYY-MM-DD (default invoiceDate + 14 days)"`
	FinalDueDate            string      `json:"finalDueDate,omitempty" jsonschema:"YYYY-MM-DD (default dueDate)"`
	Currency                string      `json:"currency,omitempty" jsonschema:"ISO currency code, e.g. ISK, EUR, USD (default ISK)"`
	Description             string      `json:"description,omitempty" jsonschema:"text printed under the totals: period, payment details, VAT notes (max 1024 chars)"`
	Reference               string      `json:"reference,omitempty" jsonschema:"reference/task shown in the header"`
	Lines                   []LineInput `json:"lines" jsonschema:"invoice lines"`
	PayorID                 string      `json:"payorId,omitempty" jsonschema:"bill a different customer than the recipient"`
	CreateClaim             bool        `json:"createClaim,omitempty" jsonschema:"create a claim (krafa) in the customer's Icelandic online bank"`
	CreateElectronicInvoice *bool       `json:"createElectronicInvoice,omitempty" jsonschema:"send as e-invoice; default is the customer setting"`
}

type listInvoicesArgs struct {
	Paging
	Query    string `json:"query,omitempty" jsonschema:"search text, e.g. customer name"`
	DateFrom string `json:"dateFrom,omitempty" jsonschema:"invoice date from, YYYY-MM-DD"`
	DateTo   string `json:"dateTo,omitempty" jsonschema:"invoice date to, YYYY-MM-DD"`
}

type invoiceIDArgs struct {
	ID string `json:"id" jsonschema:"invoice id (GUID)"`
}

type pdfArgs struct {
	ID string `json:"id" jsonschema:"invoice id (GUID)"`
}

type updateDraftArgs struct {
	ID           string      `json:"id" jsonschema:"draft invoice id (GUID)"`
	CustomerID   string      `json:"customerId,omitempty"`
	InvoiceDate  string      `json:"invoiceDate,omitempty" jsonschema:"YYYY-MM-DD"`
	DueDate      string      `json:"dueDate,omitempty" jsonschema:"YYYY-MM-DD"`
	FinalDueDate string      `json:"finalDueDate,omitempty" jsonschema:"YYYY-MM-DD"`
	Currency     string      `json:"currency,omitempty"`
	Description  *string     `json:"description,omitempty"`
	Reference    *string     `json:"reference,omitempty"`
	Lines        []LineInput `json:"lines,omitempty" jsonschema:"replaces all lines when given"`
	CreateClaim  *bool       `json:"createClaim,omitempty"`
}

type issueDraftArgs struct {
	ID               string `json:"id" jsonschema:"draft invoice id (GUID)"`
	SendEmail        bool   `json:"sendEmail" jsonschema:"true to email the invoice to the customer's email address(es)"`
	ConfirmNotIssued bool   `json:"confirmNotIssued,omitempty" jsonschema:"only after an earlier attempt failed with an unknown outcome: set true once the user has checked in Payday (payday_list_invoices) that no issued copy exists"`
}

type markPaidArgs struct {
	ID            string `json:"id" jsonschema:"invoice id (GUID)"`
	PaidDate      string `json:"paidDate" jsonschema:"YYYY-MM-DD"`
	PaymentTypeID string `json:"paymentTypeId" jsonschema:"payment type (bank account) id, from payday_list_payment_types"`
}

type cancelArgs struct {
	ID            string `json:"id" jsonschema:"invoice id (GUID)"`
	CancelledDate string `json:"cancelledDate" jsonschema:"YYYY-MM-DD"`
	RefundDate    string `json:"refundDate,omitempty" jsonschema:"YYYY-MM-DD, if a paid invoice is refunded"`
	PaymentTypeID string `json:"paymentTypeId,omitempty" jsonschema:"payment type the refund is paid from"`
}

type invoiceSummary struct {
	ID          string   `json:"id"`
	Number      *int     `json:"number"`
	Status      string   `json:"status"`
	Customer    string   `json:"customer"`
	InvoiceDate string   `json:"invoiceDate"`
	DueDate     string   `json:"dueDate"`
	PaidDate    string   `json:"paidDate,omitempty"`
	Currency    string   `json:"currency"`
	Total       *float64 `json:"totalIncludingVat"`
	Reference   string   `json:"reference,omitempty"`
}

func listInvoices(ctx context.Context, d *deps, path string, q url.Values) (*mcp.CallToolResult, any, error) {
	var page struct {
		Invoices []struct {
			ID       string `json:"id"`
			Number   *int   `json:"number"`
			Status   string `json:"status"`
			Customer struct {
				Name string `json:"name"`
			} `json:"customer"`
			InvoiceDate               string   `json:"invoiceDate"`
			DueDate                   string   `json:"dueDate"`
			PaidDate                  *string  `json:"paidDate"`
			CurrencyCode              string   `json:"currencyCode"`
			AmountIncludingVat        *float64 `json:"amountIncludingVat"`
			ForeignAmountIncludingVat *float64 `json:"foreignAmountIncludingVat"`
			Reference                 *string  `json:"reference"`
		} `json:"invoices"`
		Total   int `json:"total"`
		Page    int `json:"page"`
		Pages   int `json:"pages"`
		Summary any `json:"summary,omitempty"`
	}
	if err := d.c.JSON(ctx, "GET", path, q, nil, &page); err != nil {
		return nil, nil, err
	}
	out := struct {
		Invoices []invoiceSummary `json:"invoices"`
		Total    int              `json:"total"`
		Page     int              `json:"page"`
		Pages    int              `json:"pages"`
		Summary  any              `json:"summaryIsk,omitempty"`
	}{Invoices: []invoiceSummary{}, Total: page.Total, Page: page.Page, Pages: page.Pages, Summary: page.Summary}
	for _, inv := range page.Invoices {
		total := inv.AmountIncludingVat
		if inv.CurrencyCode != "ISK" && inv.ForeignAmountIncludingVat != nil {
			total = inv.ForeignAmountIncludingVat
		}
		out.Invoices = append(out.Invoices, invoiceSummary{
			ID: inv.ID, Number: inv.Number, Status: inv.Status, Customer: inv.Customer.Name,
			InvoiceDate: day(inv.InvoiceDate), DueDate: day(inv.DueDate), PaidDate: day(str(inv.PaidDate)),
			Currency: inv.CurrencyCode, Total: total, Reference: str(inv.Reference),
		})
	}
	return result(out)
}

func (d *deps) getInvoice(ctx context.Context, id string) (invoiceDoc, error) {
	var inv invoiceDoc
	err := d.c.JSON(ctx, "GET", "/invoices/"+pathID(id), url.Values{"include": {"lines"}}, nil, &inv)
	return inv, err
}

func registerInvoices(s *mcp.Server, d *deps) {
	addRead(s, "payday_list_invoices", "List invoices",
		"List sales invoices, newest first, with status, customer, dates and total (in the invoice currency). Filter by search text and/or invoice date range.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a listInvoicesArgs) (*mcp.CallToolResult, any, error) {
			q := a.query()
			for k, v := range map[string]string{"query": a.Query, "dateFrom": a.DateFrom, "dateTo": a.DateTo} {
				if v != "" {
					q.Set(k, v)
				}
			}
			return listInvoices(ctx, d, "/invoices/", q)
		})

	addRead(s, "payday_get_invoice", "Get invoice",
		"Get one invoice with its lines, amounts and status. For non-ISK invoices the amounts in the invoice currency are in the foreign* fields.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a invoiceIDArgs) (*mcp.CallToolResult, any, error) {
			raw, err := d.c.Do(ctx, "GET", "/invoices/"+pathID(a.ID), url.Values{"include": {"lines"}}, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_invoice_history", "Invoice history",
		"Get the event history of an invoice (created, paid, cancelled…). Email delivery is not always recorded here.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a invoiceIDArgs) (*mcp.CallToolResult, any, error) {
			raw, err := d.c.Do(ctx, "GET", "/invoices/"+pathID(a.ID)+"/history", nil, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_download_invoice_pdf", "Download invoice PDF",
		"Save an invoice (or draft) as a PDF file in the server's private PDF directory and return its path, so the user can review it.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a pdfArgs) (*mcp.CallToolResult, any, error) {
			if !guid.MatchString(a.ID) {
				return nil, nil, fmt.Errorf("id must be an invoice GUID, got %q", a.ID)
			}
			raw, err := d.c.Do(ctx, "GET", "/invoices/"+pathID(a.ID)+"/pdf", nil, nil)
			if err != nil {
				return nil, nil, err
			}
			path, err := savePDF(d.opts.PDFDir, "invoice-"+a.ID+".pdf", raw)
			if err != nil {
				return nil, nil, err
			}
			return textResult("Saved %d bytes to %s", len(raw), path)
		})

	addWrite(s, d, additive, "payday_create_invoice", "Create invoice",
		"Create a sales invoice. Defaults to a DRAFT that is not booked or sent; review it with payday_download_invoice_pdf, then use payday_issue_draft_invoice. Only use mode issue/issue_and_email when the user has explicitly confirmed the exact invoice.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a createInvoiceArgs) (*mcp.CallToolResult, any, error) {
			sp := invoiceSpec{
				CustomerID: a.CustomerID, PayorID: a.PayorID, InvoiceDate: a.InvoiceDate, DueDate: a.DueDate,
				FinalDueDate: a.FinalDueDate, Currency: a.Currency, Description: a.Description, Reference: a.Reference,
				CreateClaim: a.CreateClaim, CreateElectronicInvoice: a.CreateElectronicInvoice, Lines: a.Lines,
			}
			if sp.InvoiceDate == "" {
				sp.InvoiceDate = d.opts.Today().Format("2006-01-02")
			}
			if sp.DueDate == "" && validDate("invoiceDate", sp.InvoiceDate) == nil {
				sp.DueDate = addDays(sp.InvoiceDate, 14)
			}
			if sp.FinalDueDate == "" {
				sp.FinalDueDate = sp.DueDate
			}
			if sp.Currency == "" {
				sp.Currency = "ISK"
			}
			body, err := sp.payload()
			if err != nil {
				return nil, nil, err
			}
			switch a.Mode {
			case "", "draft":
				body["status"] = "DRAFT"
				body["sendEmail"] = false
			case "issue":
				body["sendEmail"] = false
			case "issue_and_email":
				body["sendEmail"] = true
			default:
				return nil, nil, fmt.Errorf("mode must be draft, issue or issue_and_email")
			}
			raw, err := d.c.Do(ctx, "POST", "/invoices", nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, idempotentUpdate, "payday_update_draft_invoice", "Update draft invoice",
		"Change a DRAFT invoice. Only the fields you pass change; lines, if given, replace all lines. Issued invoices cannot be edited (cancel and re-issue instead).",
		func(ctx context.Context, _ *mcp.CallToolRequest, a updateDraftArgs) (*mcp.CallToolResult, any, error) {
			inv, err := d.getInvoice(ctx, a.ID)
			if err != nil {
				return nil, nil, err
			}
			if inv.Status != "DRAFT" {
				return nil, nil, fmt.Errorf("invoice %s has status %s; only drafts can be edited", a.ID, inv.Status)
			}
			sp, err := specFromDoc(inv)
			if err != nil && a.Lines == nil {
				return nil, nil, err
			}
			for dst, v := range map[*string]string{&sp.CustomerID: a.CustomerID, &sp.InvoiceDate: a.InvoiceDate,
				&sp.DueDate: a.DueDate, &sp.FinalDueDate: a.FinalDueDate, &sp.Currency: a.Currency} {
				if v != "" {
					*dst = v
				}
			}
			if a.Description != nil {
				sp.Description = *a.Description
			}
			if a.Reference != nil {
				sp.Reference = *a.Reference
			}
			if a.CreateClaim != nil {
				sp.CreateClaim = *a.CreateClaim
			}
			if a.Lines != nil {
				sp.Lines = a.Lines
			}
			body, err := sp.payload()
			if err != nil {
				return nil, nil, err
			}
			body["status"] = "DRAFT"
			body["sendEmail"] = false
			raw, err := d.c.Do(ctx, "PUT", "/invoices/"+pathID(a.ID), nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, destructive, "payday_issue_draft_invoice", "Issue draft invoice",
		"Book a DRAFT invoice (assigning it a number) and optionally email it to the customer. "+
			"Payday cannot reliably issue a draft in place, so this creates an identical issued invoice and then deletes the draft; the issued invoice has a new id. Requires the user's explicit go-ahead.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a issueDraftArgs) (*mcp.CallToolResult, any, error) {
			return d.issueDraft(ctx, a)
		})

	addWrite(s, d, idempotentUpdate, "payday_mark_invoice_paid", "Mark invoice paid",
		"Record full payment of an issued invoice.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a markPaidArgs) (*mcp.CallToolResult, any, error) {
			if err := validDate("paidDate", a.PaidDate); err != nil {
				return nil, nil, err
			}
			if a.PaymentTypeID == "" {
				return nil, nil, fmt.Errorf("paymentTypeId is required (see payday_list_payment_types)")
			}
			inv, err := d.getInvoice(ctx, a.ID)
			if err != nil {
				return nil, nil, err
			}
			if inv.Status != "SENT" {
				return nil, nil, fmt.Errorf("invoice %s has status %q; only issued, unpaid (SENT) invoices can be marked paid", a.ID, inv.Status)
			}
			raw, err := d.c.Do(ctx, "PUT", "/invoices/"+pathID(a.ID), nil, map[string]any{
				"status": "PAID", "paidDate": a.PaidDate, "paymentType": a.PaymentTypeID,
			})
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, additive, "payday_resend_invoice_email", "Resend invoice email",
		"Email an already-issued invoice to the customer again.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a invoiceIDArgs) (*mcp.CallToolResult, any, error) {
			inv, err := d.getInvoice(ctx, a.ID)
			if err != nil {
				return nil, nil, err
			}
			switch inv.Status {
			case "SENT":
			case "DRAFT":
				return nil, nil, fmt.Errorf("invoice %s is a draft; use payday_issue_draft_invoice with sendEmail=true", a.ID)
			default:
				// The API resends by setting status SENT, which would reopen a paid
				// or cancelled invoice; refuse anything not confirmed as SENT.
				return nil, nil, fmt.Errorf("invoice %s has status %q; only SENT invoices can be resent through the API. Resend it from the Payday web app instead", a.ID, inv.Status)
			}
			raw, err := d.c.Do(ctx, "PUT", "/invoices/"+pathID(a.ID), nil, map[string]any{"status": "SENT", "sendEmail": true})
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, destructive, "payday_cancel_invoice", "Cancel invoice",
		"Cancel (credit) an issued invoice. For a paid invoice give refundDate and paymentTypeId.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a cancelArgs) (*mcp.CallToolResult, any, error) {
			if err := validDate("cancelledDate", a.CancelledDate); err != nil {
				return nil, nil, err
			}
			body := map[string]any{"status": "CANCELLED", "cancelledDate": a.CancelledDate}
			if a.RefundDate != "" {
				if err := validDate("refundDate", a.RefundDate); err != nil {
					return nil, nil, err
				}
				body["refundDate"] = a.RefundDate
			}
			if a.PaymentTypeID != "" {
				body["paymentType"] = a.PaymentTypeID
			}
			raw, err := d.c.Do(ctx, "PUT", "/invoices/"+pathID(a.ID), nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, destructive, "payday_delete_draft_invoice", "Delete draft invoice",
		"Delete a DRAFT invoice. Issued invoices cannot be deleted; cancel them instead.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a invoiceIDArgs) (*mcp.CallToolResult, any, error) {
			inv, err := d.getInvoice(ctx, a.ID)
			if err != nil {
				return nil, nil, err
			}
			if inv.Status != "DRAFT" {
				return nil, nil, fmt.Errorf("invoice %s has status %s; only drafts can be deleted (use payday_cancel_invoice)", a.ID, inv.Status)
			}
			if _, err := d.c.Do(ctx, "DELETE", "/invoices/"+pathID(a.ID), nil, nil); err != nil {
				return nil, nil, err
			}
			return textResult("Deleted draft invoice %s", a.ID)
		})
}

// savePDF writes data to dir/name with mode 0600. dir defaults to a per-user
// cache directory and is created with mode 0700. The file is written to a temp
// file and renamed into place, so an existing symlink at the target is replaced
// rather than followed.
func savePDF(dir, name string, data []byte) (string, error) {
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("no PDF directory: set PAYDAY_PDF_DIR (%v)", err)
		}
		dir = filepath.Join(cache, "payday-mcp")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*.pdf") // created 0600
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// issueState remembers, for this server process, drafts whose issuance
// succeeded or ended with an unknown outcome, so a retry cannot silently create
// a second booked (and possibly emailed) invoice.
type issueState struct {
	mu     sync.Mutex
	busy   map[string]bool   // draft id → an issue call is in flight
	issued map[string]string // draft id → issued invoice id, or "" if the outcome is unknown
}

func (d *deps) issueDraft(ctx context.Context, a issueDraftArgs) (*mcp.CallToolResult, any, error) {
	// Fence on a canonical id, so "ABC…" and "abc…" are the same draft.
	key := strings.ToLower(strings.TrimSpace(a.ID))
	st := &d.issue
	st.mu.Lock()
	if st.busy == nil {
		st.busy, st.issued = map[string]bool{}, map[string]string{}
	}
	if st.busy[key] {
		st.mu.Unlock()
		return nil, nil, fmt.Errorf("draft %s is already being issued", a.ID)
	}
	if prev, seen := st.issued[key]; seen && (prev != "" || !a.ConfirmNotIssued) {
		st.mu.Unlock()
		if prev != "" {
			return nil, nil, fmt.Errorf("draft %s was already issued as invoice %s; delete the leftover draft instead of issuing it again", a.ID, prev)
		}
		return nil, nil, fmt.Errorf("an earlier attempt to issue draft %s ended with an unknown outcome. Check payday_list_invoices for an issued copy; only if there is none, retry with confirmNotIssued=true", a.ID)
	}
	st.busy[key] = true
	st.mu.Unlock()
	defer func() { st.mu.Lock(); delete(st.busy, key); st.mu.Unlock() }()
	record := func(issuedID string) { st.mu.Lock(); st.issued[key] = issuedID; st.mu.Unlock() }

	inv, err := d.getInvoice(ctx, a.ID)
	if err != nil {
		return nil, nil, err
	}
	if inv.Status != "DRAFT" {
		return nil, nil, fmt.Errorf("invoice %s has status %s, not DRAFT", a.ID, inv.Status)
	}
	sp, err := specFromDoc(inv)
	if err != nil {
		return nil, nil, fmt.Errorf("rebuilding draft: %w", err)
	}
	body, err := sp.payload()
	if err != nil {
		return nil, nil, fmt.Errorf("rebuilding draft: %w", err)
	}
	body["sendEmail"] = a.SendEmail
	var issued struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	// JSONOnce: no 401 replay and no redirects, so one call is at most one POST.
	if err := d.c.JSONOnce(ctx, "POST", "/invoices", nil, body, &issued); err != nil {
		if rejected(err) {
			return nil, nil, fmt.Errorf("Payday rejected issuing draft %s; nothing was created and the draft was kept: %w", a.ID, err)
		}
		record("")
		return nil, nil, fmt.Errorf("issuing draft %s failed and the outcome is unknown: Payday may or may not have created the invoice%s. "+
			"The draft was kept. Do not retry blindly: check payday_list_invoices for an issued copy first. (%w)",
			a.ID, map[bool]string{true: " and emailed it", false: ""}[a.SendEmail], err)
	}
	newID := strings.ToLower(issued.ID)
	if !guid.MatchString(issued.ID) || newID == key || issued.Status != "SENT" {
		if guid.MatchString(issued.ID) && newID != key {
			record(issued.ID) // something was created; never issue this draft again
		} else {
			record("")
		}
		return nil, nil, fmt.Errorf("Payday answered the issue request for draft %s without confirming a new issued invoice (id %q, status %q). "+
			"The draft was kept. Check payday_list_invoices before doing anything else", a.ID, issued.ID, issued.Status)
	}
	record(issued.ID)
	res := map[string]any{
		"issuedInvoiceId": issued.ID,
		"status":          issued.Status,
		"emailed":         a.SendEmail,
		"note":            "Payday assigns the invoice number a few seconds after issuing; fetch the invoice to see it.",
	}
	// Read the new invoice back before removing the draft, so the draft is
	// only deleted once the replacement demonstrably exists and is issued.
	if check, err := d.getInvoice(ctx, issued.ID); err != nil || !strings.EqualFold(check.ID, issued.ID) || check.Status != "SENT" {
		res["warning"] = fmt.Sprintf("invoice %s was issued, but reading it back failed, so draft %s was kept. Check both in Payday, then delete the draft with payday_delete_draft_invoice", issued.ID, a.ID)
		return result(res)
	}
	if _, err := d.c.Do(ctx, "DELETE", "/invoices/"+pathID(a.ID), nil, nil); err != nil {
		res["warning"] = fmt.Sprintf("invoice issued, but deleting draft %s failed: %v — delete it manually so it is not issued twice", a.ID, err)
	} else {
		res["deletedDraftId"] = a.ID
	}
	return result(res)
}

// rejected reports whether Payday definitely refused a write (so nothing was
// created), as opposed to a server error, timeout or lost response.
func rejected(err error) bool {
	var apiErr *payday.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Status {
	case 400, 401, 403, 404, 405, 415, 422:
		return true
	}
	return false
}
