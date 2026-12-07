package tools

import (
	"context"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noArgs struct{}

type productsArgs struct {
	Paging
	Query string `json:"query,omitempty" jsonschema:"search text (name or SKU)"`
}

type expensesArgs struct {
	Paging
	From  string `json:"from,omitempty" jsonschema:"start date YYYY-MM-DD"`
	To    string `json:"to,omitempty" jsonschema:"end date YYYY-MM-DD"`
	Query string `json:"query,omitempty" jsonschema:"search text"`
}

func registerReference(s *mcp.Server, d *deps) {
	get := func(path string, q url.Values) mcp.ToolHandlerFor[noArgs, any] {
		return func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := d.c.Do(ctx, "GET", path, q, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		}
	}
	addRead(s, "payday_get_company", "Get company",
		"Get the Payday company this server is connected to (name, kennitala, VAT number).", get("/companies/me", nil))
	addRead(s, "payday_list_currencies", "List currencies",
		"List currencies Payday supports, with the current ISK exchange rate.", get("/general/currency", nil))
	addRead(s, "payday_list_vat_rates", "List VAT rates",
		"List the VAT percentages allowed on invoice lines.", get("/general/vat", nil))
	addRead(s, "payday_list_payment_types", "List payment types",
		"List sales payment types (bank accounts). Their ids are needed to mark invoices paid or cancel/refund them.",
		get("/sales/paymenttypes", nil))

	addRead(s, "payday_list_products", "List products",
		"List products/services in the catalogue.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a productsArgs) (*mcp.CallToolResult, any, error) {
			q := a.query()
			q.Set("orderBy", "created")
			q.Set("order", "desc")
			if a.Query != "" {
				q.Set("query", a.Query)
			}
			raw, err := d.c.Do(ctx, "GET", "/products/", q, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})

	addRead(s, "payday_list_expenses", "List expenses",
		"List expenses (purchases) with their lines, optionally filtered by date range and search text.",
		func(ctx context.Context, _ *mcp.CallToolRequest, a expensesArgs) (*mcp.CallToolResult, any, error) {
			q := a.query()
			q.Set("include", "lines")
			for k, v := range map[string]string{"from": a.From, "to": a.To, "query": a.Query} {
				if v != "" {
					q.Set(k, v)
				}
			}
			raw, err := d.c.Do(ctx, "GET", "/expenses", q, nil)
			if err != nil {
				return nil, nil, err
			}
			return rawResult(raw)
		})
}
