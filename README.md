# payday-mcp

An [MCP](https://modelcontextprotocol.io) server that lets an AI assistant (Claude Code, Claude Desktop, Cursor, or any MCP client) work with [Payday.is](https://payday.is), the Icelandic invoicing and accounting service.

With it, your assistant can look up customers and invoices, draft and issue invoices, set up recurring billing, download invoice PDFs and record payments, with you approving each step.

- Single static Go binary, stdio transport, no runtime dependencies
- **Draft-first** invoicing: the assistant drafts, you review the PDF, then it issues
- **Read-only mode** that removes every write tool
- Works against Payday production or the Payday **sandbox**

> **Unofficial.** This project is not affiliated with or endorsed by Payday ehf. It acts on your real accounting data with your API credentials. Start with the sandbox or read-only mode, and review what the assistant proposes before approving writes.

## Contents

- [Install](#install)
- [Get Payday API credentials](#get-payday-api-credentials)
- [Configure](#configure)
- [Connect to your MCP client](#connect-to-your-mcp-client)
- [Tools](#tools)
- [Safety design](#safety-design)
- [Example prompts](#example-prompts)
- [Payday API notes](#payday-api-notes)
- [Development](#development)

## Install

Requires Go 1.27 or newer.

```sh
go install github.com/clockwork-iceland/payday-mcp/cmd/payday-mcp@latest
```

This puts `payday-mcp` in `$(go env GOPATH)/bin`, usually `~/go/bin`. Or build from source:

```sh
git clone https://github.com/clockwork-iceland/payday-mcp.git
cd payday-mcp
go build -o bin/payday-mcp ./cmd/payday-mcp
```

Check it runs with `payday-mcp --version`.

## Get Payday API credentials

1. Log in to Payday as a company administrator.
2. Go to **Company settings → API** and create an API app.
3. Copy the **client ID** and **client secret**.

For experiments, get credentials for the Payday sandbox the same way (contact Payday if you don't have a sandbox account). The sandbox API lives at `api.test.payday.is` and has its own login and data.

Treat the secret like a password: it gives full API access to your company's books.

## Configure

All settings are environment variables. You can pass them from your MCP client's config, or put them in a dotenv file (see [`.env.example`](.env.example)).

| Variable | Meaning |
|---|---|
| `PAYDAY_CLIENT_ID`, `PAYDAY_CLIENT_SECRET` | Production credentials (required) |
| `PAYDAY_ENV` | `production` (default) or `test` (sandbox, `api.test.payday.is`) |
| `TEST_PAYDAY_CLIENT_ID`, `TEST_PAYDAY_CLIENT_SECRET` | Sandbox credentials, used when `PAYDAY_ENV=test` (falls back to the production variables) |
| `PAYDAY_READ_ONLY` | `true` to expose only read tools |
| `PAYDAY_PDF_DIR` | Where downloaded invoice PDFs are saved (default: `payday-mcp` in your user cache dir, e.g. `~/.cache/payday-mcp`; created mode 0700, files 0600) |
| `PAYDAY_ENV_FILE` | Dotenv file to read the above from (default: `.env.local` in the working directory, if present) |
| `PAYDAY_BASE_URL` | Override the API URL (testing only) |
| `PAYDAY_WORKFLOW_DIR` | Opt into the experimental [guarded invoice workflow](docs/guarded-workflow.md). Leave unset. |

Real environment variables override values from the dotenv file. Since MCP clients start the server from an unpredictable working directory, set `PAYDAY_ENV_FILE` to an absolute path if you use one.

## Connect to your MCP client

In the examples below, replace `/path/to/payday-mcp` with the binary's location (e.g. `~/go/bin/payday-mcp`, expanded to a full path).

### Claude Code

```sh
claude mcp add payday --scope user \
  -e PAYDAY_CLIENT_ID=your-client-id \
  -e PAYDAY_CLIENT_SECRET=your-client-secret \
  -- /path/to/payday-mcp
```

Or keep the credentials in a file outside any repository:

```sh
claude mcp add payday --scope user \
  -e PAYDAY_ENV_FILE=/home/you/.config/payday-mcp/env \
  -- /path/to/payday-mcp
```

A good setup is two registrations: a sandbox one for trying things (`-e PAYDAY_ENV=test`, named e.g. `payday-test`), and a production one, read-only at first (`-e PAYDAY_READ_ONLY=true`).

### Claude Desktop

Edit `claude_desktop_config.json` (Settings → Developer → Edit Config):

```json
{
  "mcpServers": {
    "payday": {
      "command": "/path/to/payday-mcp",
      "env": {
        "PAYDAY_ENV_FILE": "/home/you/.config/payday-mcp/env"
      }
    }
  }
}
```

### Other clients

Any MCP client that can launch a stdio server works: run `/path/to/payday-mcp` with the environment variables above. The server logs to stderr; stdout carries the MCP protocol.

## Tools

**Read** (safe, always available):

| Tool | Does |
|---|---|
| `payday_get_company` | Your company's details |
| `payday_list_customers`, `payday_get_customer` | Find and inspect customers |
| `payday_list_customer_invoices`, `payday_customer_statement` | A customer's invoices and account statement |
| `payday_list_invoices`, `payday_get_invoice`, `payday_invoice_history` | Search invoices, inspect one, see its change history |
| `payday_download_invoice_pdf` | Save an invoice PDF to `PAYDAY_PDF_DIR` and return its path (the assistant cannot choose where it is written) |
| `payday_list_recurring_invoices`, `payday_get_recurring_invoice`, `payday_list_recurring_generated_invoices` | Recurring billing templates and what they produced |
| `payday_list_products`, `payday_list_expenses` | Products and expenses |
| `payday_list_currencies`, `payday_list_vat_rates`, `payday_list_payment_types` | Reference data |

**Write** (removed when `PAYDAY_READ_ONLY=true`):

| Tool | Does |
|---|---|
| `payday_create_customer`, `payday_update_customer` | Create or edit a customer |
| `payday_create_invoice` | Create an invoice, as a draft by default |
| `payday_update_draft_invoice`, `payday_delete_draft_invoice` | Edit or delete a draft (refuses issued invoices) |
| `payday_issue_draft_invoice` | Issue a reviewed draft, optionally emailing it |
| `payday_resend_invoice_email` | Email an issued invoice again |
| `payday_mark_invoice_paid` | Record a payment |
| `payday_cancel_invoice` | Cancel an issued invoice |
| `payday_create_recurring_invoice`, `payday_update_recurring_invoice`, `payday_delete_recurring_invoice` | Manage recurring billing |

Write tools carry MCP annotations (destructive, idempotent) so clients can prompt for confirmation, but annotations and assistant instructions are advisory, not a security boundary. If you need a hard guarantee, use `PAYDAY_READ_ONLY=true`.

## Safety design

- **Draft first.** `payday_create_invoice` creates a draft unless told otherwise. The intended flow is: draft → `payday_download_invoice_pdf` → you review → `payday_issue_draft_invoice`.
- **No status-flip sending.** Changing a draft's status to `SENT` through the API can make Payday settle the invoice as *paid* (observed in the sandbox). `payday_issue_draft_invoice` instead creates an identical issued invoice and then deletes the draft. If issuing fails, the draft is left untouched.
- **Drafts only.** Edit and delete tools refuse issued invoices; cancel those instead.
- **Validation before the network.** Dates, VAT rates (0/11/24 %), lines and the 1024-character description limit are checked before anything reaches Payday.
- **Confirmation by instruction.** The server tells the assistant to confirm amounts, recipients and dates with you before any write.
- **Credentials stay local.** They are read from the environment, used only to call Payday, and never returned by a tool.

For stricter, enforced draft → review → approve issuance there is an experimental [guarded invoice workflow](docs/guarded-workflow.md). It is off by default.

## Example prompts

- "Which invoices are overdue, and how much is outstanding per customer?"
- "Draft an invoice to Acme ehf. for 10 hours of consulting at 18,000 ISK + VAT, due in 14 days. Show me the PDF."
- "That looks right. Issue it and email it to the customer."
- "Mark invoice 1042 as paid by bank transfer on 3 March."
- "Set up a monthly recurring invoice for Acme starting next month, same lines as invoice 1042."

## Payday API notes

Things learned the hard way, useful if you extend the server:

- Requests need the `Api-Version: alpha` header, and Cloudflare rejects some default HTTP user agents.
- Bearer tokens last 24 h. The client caches and refreshes them, retrying once on 401.
- For non-ISK documents, line prices and totals in the invoice currency are in the `foreign*` fields.
- The invoice `description` prints under the totals. A customer's `invoiceNotes` does not print.
- `foreignSsn` holds a foreign VAT/company ID and prints as "ID." on the invoice.
- Invoice numbers are assigned a few seconds after issuing.
- Invoice list filters that work: `query`, `dateFrom`, `dateTo`. `status` is ignored.

## Development

```sh
go test ./...                          # unit tests against a fake Payday server, no network
go vet ./...
go build -ldflags "-X main.version=v0.1.0" -o bin/payday-mcp ./cmd/payday-mcp
PAYDAY_ENV=test bin/payday-mcp         # run against the sandbox
```

To poke at the server by hand, the [MCP Inspector](https://github.com/modelcontextprotocol/inspector) works well:

```sh
npx @modelcontextprotocol/inspector -e PAYDAY_ENV=test -e PAYDAY_ENV_FILE=$PWD/.env.local bin/payday-mcp
```

Layout:

```
cmd/payday-mcp/      entry point: config, server setup, stdio transport
internal/config/     environment and dotenv loading
internal/payday/     Payday REST client (auth, token cache, retries)
internal/tools/      MCP tool definitions, one file per area
docs/                guarded workflow docs and generated JSON schemas
```

Never commit `.env.local` or real customer data. Use the sandbox and made-up names in tests.

## License

[MIT](LICENSE)
