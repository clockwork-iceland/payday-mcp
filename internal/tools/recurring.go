package tools

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type recurringDoc struct {
	ID                       string    `json:"id"`
	Active                   bool      `json:"active"`
	Customer                 idDoc     `json:"customer"`
	IntervalType             string    `json:"intervalType"`
	NumberOfOccurrencesLeft  *int      `json:"numberOfOccurrencesLeft"`
	NextInvoiceDate          string    `json:"nextInvoiceDate"`
	DueDateDaysAfter         int       `json:"dueDateDaysAfter"`
	DueDateType              string    `json:"dueDateType"`
	FinalDueDateDaysAfter    int       `json:"finalDueDateDaysAfter"`
	FinalDueDateType         string    `json:"finalDueDateType"`
	Reference                *string   `json:"reference"`
	Description              *string   `json:"description"`
	SendEmail                bool      `json:"sendEmail"`
	CurrencyCode             string    `json:"currencyCode"`
	CreateClaim              bool      `json:"createClaim"`
	CreateElectronicInvoice  bool      `json:"createElectronicInvoice"`
	ElectronicInvoicePartyID *string   `json:"electronicInvoicePartyId"`
	AccountingCost           *string   `json:"accountingCost"`
	Lines                    []lineDoc `json:"lines"`
}

// RecurringFields are the settable recurring-invoice properties. Nil means unset/unchanged.
type RecurringFields struct {
	CustomerID              *string     `json:"customerId,omitempty" jsonschema:"customer id (GUID)"`
	Active                  *bool       `json:"active,omitempty" jsonschema:"whether invoices are generated (default true on create)"`
	IntervalType            *string     `json:"intervalType,omitempty" jsonschema:"how often, e.g. MONTHLY (default), WEEKLY, QUARTERLY, YEARLY"`
	NextInvoiceDate         *string     `json:"nextInvoiceDate,omitempty" jsonschema:"date of the next generated invoice, YYYY-MM-DD"`
	NumberOfOccurrencesLeft *int        `json:"numberOfOccurrencesLeft,omitempty" jsonschema:"stop after this many invoices; omit for no end"`
	DueDateDaysAfter        *int        `json:"dueDateDaysAfter,omitempty" jsonschema:"due date = invoice date + N days (default 14)"`
	FinalDueDateDaysAfter   *int        `json:"finalDueDateDaysAfter,omitempty" jsonschema:"final due date = invoice date + N days (default = dueDateDaysAfter)"`
	Currency                *string     `json:"currency,omitempty" jsonschema:"ISO currency code (default ISK)"`
	Description             *string     `json:"description,omitempty" jsonschema:"text printed under the totals of every generated invoice (max 1024)"`
	Reference               *string     `json:"reference,omitempty"`
	SendEmail               *bool       `json:"sendEmail,omitempty" jsonschema:"email each generated invoice to the customer"`
	CreateClaim             *bool       `json:"createClaim,omitempty" jsonschema:"create a claim in the customer's Icelandic online bank"`
	CreateElectronicInvoice *bool       `json:"createElectronicInvoice,omitempty"`
	Lines                   []LineInput `json:"lines,omitempty" jsonschema:"invoice lines; on update, replaces all lines"`
}

type updateRecurringArgs struct {
	ID string `json:"id" jsonschema:"recurring invoice id (GUID)"`
	RecurringFields
}

type recurringIDArgs struct {
	ID string `json:"id" jsonschema:"recurring invoice id (GUID)"`
}

type recurringInvoicesArgs struct {
	ID string `json:"id" jsonschema:"recurring invoice id (GUID)"`
	Paging
}

// recurringPayload builds the full PUT/POST body from the current state plus overrides.
func recurringPayload(cur recurringDoc, f RecurringFields) (map[string]any, error) {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	customer, interval, next := cur.Customer.ID, cur.IntervalType, day(cur.NextInvoiceDate)
	currency, desc, ref := cur.CurrencyCode, str(cur.Description), str(cur.Reference)
	set(&customer, f.CustomerID)
	set(&interval, f.IntervalType)
	set(&next, f.NextInvoiceDate)
	set(&currency, f.Currency)
	set(&desc, f.Description)
	set(&ref, f.Reference)

	pick := func(cur bool, v *bool) bool {
		if v != nil {
			return *v
		}
		return cur
	}
	pickInt := func(cur int, v *int) int {
		if v != nil {
			return *v
		}
		return cur
	}
	due := pickInt(cur.DueDateDaysAfter, f.DueDateDaysAfter)
	finalDue := pickInt(cur.FinalDueDateDaysAfter, f.FinalDueDateDaysAfter)
	if f.FinalDueDateDaysAfter == nil && finalDue < due {
		finalDue = due
	}

	if customer == "" {
		return nil, fmt.Errorf("customerId is required")
	}
	if err := validDate("nextInvoiceDate", next); err != nil {
		return nil, err
	}
	if finalDue < due {
		return nil, fmt.Errorf("finalDueDateDaysAfter must be >= dueDateDaysAfter")
	}
	if len(desc) > 1024 {
		return nil, fmt.Errorf("description is %d characters; Payday allows 1024", len(desc))
	}
	lines := f.Lines
	if lines == nil {
		for _, l := range cur.Lines {
			in, err := l.input(cur.CurrencyCode)
			if err != nil {
				return nil, err
			}
			lines = append(lines, in)
		}
	}
	linesBody, err := linesPayload(lines)
	if err != nil {
		return nil, err
	}

	occurrences := cur.NumberOfOccurrencesLeft
	if f.NumberOfOccurrencesLeft != nil {
		occurrences = f.NumberOfOccurrencesLeft
	}
	return map[string]any{
		"active":                  pick(cur.Active, f.Active),
		"customer":                map[string]string{"id": customer},
		"intervalType":            strings.ToUpper(interval),
		"numberOfOccurrencesLeft": occurrences,
		"nextInvoiceDate":         next,
		"dueDateDaysAfter":        due,
		"dueDateType":             orDefault(cur.DueDateType, "DAYSLATER"),
		"finalDueDateDaysAfter":   finalDue,
		"finalDueDateType":        orDefault(cur.FinalDueDateType, "DAYSLATER"),
		"reference":               ref,
		"description":             desc,
		"sendEmail":               pick(cur.SendEmail, f.SendEmail),
		"currencyCode":            strings.ToUpper(currency),
		"createClaim":             pick(cur.CreateClaim, f.CreateClaim),
		"createElectronicInvoice": pick(cur.CreateElectronicInvoice, f.CreateElectronicInvoice),
		"lines":                   linesBody,
	}, nil
}

func registerRecurring(s *mcp.Server, d *deps) {
	addRead(s, "payday_list_recurring_invoices", "List recurring invoices",
		"List recurring invoice templates with customer, interval, next invoice date and lines.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a Paging) (*mcp.CallToolResult, any, error) {
			q := a.query()
			q.Set("include", "lines")
			raw, err := d.c.Do(ctx, "GET", "/recurring/invoices/", q, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_get_recurring_invoice", "Get recurring invoice",
		"Get one recurring invoice template with its lines.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a recurringIDArgs) (*mcp.CallToolResult, any, error) {
			raw, err := d.c.Do(ctx, "GET", "/recurring/invoices/"+pathID(a.ID), url.Values{"include": {"lines"}}, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_list_recurring_generated_invoices", "Invoices from a recurring template",
		"List the invoices a recurring template has generated so far.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a recurringInvoicesArgs) (*mcp.CallToolResult, any, error) {
			return listInvoices(ctx, d, "/recurring/invoices/"+pathID(a.ID)+"/invoice", a.query())
		})

	addWrite(s, d, additive, "payday_create_recurring_invoice", "Create recurring invoice",
		"Create a recurring invoice template that generates (and, with sendEmail, emails) invoices automatically. Consider active=false first so the user can review it in Payday, then activate with payday_update_recurring_invoice.",
		func(ctx context.Context, _ *mcp.CallToolRequest, f RecurringFields) (*mcp.CallToolResult, any, error) {
			if f.NextInvoiceDate == nil {
				return nil, nil, fmt.Errorf("nextInvoiceDate is required")
			}
			defaults := recurringDoc{Active: true, IntervalType: "MONTHLY", CurrencyCode: "ISK", DueDateDaysAfter: 14}
			body, err := recurringPayload(defaults, f)
			if err != nil {
				return nil, nil, err
			}
			raw, err := d.c.Do(ctx, "POST", "/recurring/invoices", nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, idempotentUpdate, "payday_update_recurring_invoice", "Update recurring invoice",
		"Change a recurring invoice template: activate/pause it (active), change price/lines, next date, description, etc. Only the fields you pass change; lines, if given, replace all lines.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a updateRecurringArgs) (*mcp.CallToolResult, any, error) {
			var cur recurringDoc
			if err := d.c.JSON(ctx, "GET", "/recurring/invoices/"+pathID(a.ID), url.Values{"include": {"lines"}}, nil, &cur); err != nil {
				return nil, nil, err
			}
			body, err := recurringPayload(cur, a.RecurringFields)
			if err != nil {
				return nil, nil, err
			}
			raw, err := d.c.Do(ctx, "PUT", "/recurring/invoices/"+pathID(a.ID), nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, destructive, "payday_delete_recurring_invoice", "Delete recurring invoice",
		"Delete a recurring invoice template. Invoices it already generated are kept. To pause instead, set active=false.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a recurringIDArgs) (*mcp.CallToolResult, any, error) {
			if _, err := d.c.Do(ctx, "DELETE", "/recurring/invoices/"+pathID(a.ID), nil, nil); err != nil {
				return nil, nil, err
			}
			return textResult("Deleted recurring invoice %s", a.ID)
		})
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
