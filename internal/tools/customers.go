package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CustomerFields are the writable customer properties. Nil means "not set / unchanged".
type CustomerFields struct {
	Name                         *string `json:"name,omitempty" jsonschema:"customer name (required for foreign customers; ignored when ssn is set, as Registers Iceland supplies it)"`
	SSN                          *string `json:"ssn,omitempty" jsonschema:"Icelandic kennitala (10 digits). Omit for foreign customers"`
	ForeignSSN                   *string `json:"foreignSsn,omitempty" jsonschema:"foreign company or VAT ID, printed as ID on invoices"`
	Language                     *string `json:"language,omitempty" jsonschema:"invoice language: is or en"`
	Address                      *string `json:"address,omitempty"`
	ZipCode                      *string `json:"zipCode,omitempty"`
	City                         *string `json:"city,omitempty"`
	Country                      *string `json:"country,omitempty"`
	Email                        *string `json:"email,omitempty" jsonschema:"invoice email; several addresses may be separated by commas"`
	Contact                      *string `json:"contact,omitempty" jsonschema:"contact person"`
	Phone                        *string `json:"phone,omitempty"`
	Comment                      *string `json:"comment,omitempty" jsonschema:"internal note, not printed on invoices"`
	SendElectronicInvoices       *bool   `json:"sendElectronicInvoices,omitempty" jsonschema:"send e-invoices (XML) to this customer"`
	DueDateDefaultDaysAfter      *int    `json:"dueDateDefaultDaysAfter,omitempty"`
	FinalDueDateDefaultDaysAfter *int    `json:"finalDueDateDefaultDaysAfter,omitempty"`
}

func (f CustomerFields) apply(m map[string]any) {
	buf, _ := json.Marshal(f)
	json.Unmarshal(buf, &m)
}

type listCustomersArgs struct {
	Paging
	Query string `json:"query,omitempty" jsonschema:"search by name, kennitala or email"`
}

type customerRef struct {
	ID     string `json:"id,omitempty" jsonschema:"customer id (GUID)"`
	Number string `json:"number,omitempty" jsonschema:"customer number, if id is not known"`
}

type updateCustomerArgs struct {
	ID string `json:"id" jsonschema:"customer id (GUID)"`
	CustomerFields
}

type customerInvoicesArgs struct {
	ID string `json:"id" jsonschema:"customer id (GUID)"`
	Paging
}

type statementArgs struct {
	ID       string `json:"id" jsonschema:"customer id (GUID)"`
	DateFrom string `json:"dateFrom" jsonschema:"YYYY-MM-DD"`
	DateTo   string `json:"dateTo" jsonschema:"YYYY-MM-DD"`
	Paging
}

// customerSummary keeps list output small.
type customerSummary struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	SSN        *string `json:"ssn,omitempty"`
	ForeignSSN *string `json:"foreignSsn,omitempty"`
	Email      *string `json:"email,omitempty"`
	City       *string `json:"city,omitempty"`
	Country    *string `json:"country,omitempty"`
	Archived   bool    `json:"archived,omitempty"`
}

var customerReadOnlyKeys = []string{"id", "created", "edited", "refetch", "archived"}

func registerCustomers(s *mcp.Server, d *deps) {
	addRead(s, "payday_list_customers", "List customers",
		"List or search customers. Returns id, name, kennitala/foreign ID and email for each.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a listCustomersArgs) (*mcp.CallToolResult, any, error) {
			var page struct {
				Customers []customerSummary `json:"customers"`
				Total     int               `json:"total"`
				Page      int               `json:"page"`
				Pages     int               `json:"pages"`
			}
			q, path := a.query(), "/customers"
			if a.Query != "" {
				q.Set("query", a.Query)
				path = "/customers/search/"
			}
			if err := d.c.JSON(ctx, "GET", path, q, nil, &page); err != nil {
				return nil, nil, err
			}
			return result(page)
		})

	addRead(s, "payday_get_customer", "Get customer",
		"Get one customer by id or customer number.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a customerRef) (*mcp.CallToolResult, any, error) {
			path := "/customers/" + pathID(a.ID)
			switch {
			case a.ID != "":
			case a.Number != "":
				path = "/customers/number/" + pathID(a.Number)
			default:
				return nil, nil, fmt.Errorf("give id or number")
			}
			raw, err := d.c.Do(ctx, "GET", path, nil, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_list_customer_invoices", "List a customer's invoices",
		"List invoices issued to one customer, newest first.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a customerInvoicesArgs) (*mcp.CallToolResult, any, error) {
			q := a.query()
			return listInvoices(ctx, d, "/customers/"+pathID(a.ID)+"/invoice", q)
		})

	addRead(s, "payday_customer_statement", "Customer account statement",
		"Get a customer's account statement (invoices, payments, balance) for a date range.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a statementArgs) (*mcp.CallToolResult, any, error) {
			if err := validDate("dateFrom", a.DateFrom); err != nil {
				return nil, nil, err
			}
			if err := validDate("dateTo", a.DateTo); err != nil {
				return nil, nil, err
			}
			q := a.query()
			q.Set("dateFrom", a.DateFrom)
			q.Set("dateTo", a.DateTo)
			raw, err := d.c.Do(ctx, "GET", "/customers/"+pathID(a.ID)+"/accountStatement", q, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, additive, "payday_create_customer", "Create customer",
		"Create a customer. For Icelandic companies/people give ssn (kennitala); for foreign ones give name, address and optionally foreignSsn (VAT ID). Check payday_list_customers first to avoid duplicates.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a CustomerFields) (*mcp.CallToolResult, any, error) {
			if (a.SSN == nil || *a.SSN == "") && (a.Name == nil || *a.Name == "") {
				return nil, nil, fmt.Errorf("name is required when ssn is not given")
			}
			body := map[string]any{}
			a.apply(body)
			raw, err := d.c.Do(ctx, "POST", "/customers", nil, body)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addWrite(s, d, idempotentUpdate, "payday_update_customer", "Update customer",
		"Change fields on an existing customer. Only the fields you pass are changed.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a updateCustomerArgs) (*mcp.CallToolResult, any, error) {
			if a.ID == "" {
				return nil, nil, fmt.Errorf("id is required")
			}
			var current map[string]any
			if err := d.c.JSON(ctx, "GET", "/customers/"+pathID(a.ID), nil, nil, &current); err != nil {
				return nil, nil, err
			}
			for _, k := range customerReadOnlyKeys {
				delete(current, k)
			}
			a.CustomerFields.apply(current)
			raw, err := d.c.Do(ctx, "PUT", "/customers/"+pathID(a.ID), nil, current)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

}
