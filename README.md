# payday-mcp

An [MCP](https://modelcontextprotocol.io) server that lets an AI assistant (Claude Code, Claude Desktop, Cursor, or any MCP client) work with [Payday.is](https://payday.is), the Icelandic invoicing and accounting service.

With it, your assistant can look up customers and invoices, draft and issue invoices, set up recurring billing, download invoice PDFs and record payments. Your AI client asks you before each write, as long as you keep its permission prompts on (see [Safety](#safety-design)).

- Single static Go binary, stdio transport, no runtime dependencies
- **Draft-first** invoicing: the assistant drafts, you review the PDF, then it issues
- **Read-only mode** that removes every write tool
- Works against Payday production or the Payday **sandbox**

> **Unofficial.** This project is not affiliated with or endorsed by Payday ehf. It acts on your real accounting data with your API credentials. Start with the sandbox or read-only mode, and review what the assistant proposes before approving writes.

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [Configuration reference](#configuration-reference)
- [Tools](#tools)
- [Safety design](#safety-design)
- [Example prompts](#example-prompts)
- [Payday API notes](#payday-api-notes)
- [Development](#development)

## Install

Pick one. All give you the same `payday-mcp` program.

**npx (easiest, needs Node.js 18+).** Nothing to install up front. Run setup (see [Quick start](#quick-start)) and it copies the right binary for your OS to a private folder and connects your AI apps:

```sh
npx -y payday-mcp setup
```

Run npx from your home folder, not from inside a project: in a project folder, npx prefers a `payday-mcp` that the project itself provides.

**Prebuilt binary.** Download the archive for your OS and CPU from [GitHub Releases](https://github.com/clockwork-iceland/payday-mcp/releases/latest) (Linux, macOS and Windows; amd64 and arm64), unpack it, and put `payday-mcp` somewhere on your `PATH`. Verify downloads against `checksums.txt`. On macOS, if Gatekeeper blocks the unsigned binary, run `xattr -d com.apple.quarantine payday-mcp`.

**Go 1.27+:**

```sh
go install github.com/clockwork-iceland/payday-mcp/cmd/payday-mcp@latest
```

This puts `payday-mcp` in `~/go/bin`; add that to your `PATH` or use the full path.

## Quick start

**1. Get Payday API credentials.** Log in to Payday as a company administrator, go to **Company settings → API**, create an API app and keep its **client ID** and **client secret** at hand. Treat the secret like a password: it gives full API access to your company's books.

**2. Run setup** in a terminal, from your home folder:

```sh
npx -y payday-mcp setup
```

(With a downloaded binary: `payday-mcp setup`.) Setup then:

1. asks for the client ID and secret (the secret is not shown as you type) and checks them with Payday;
2. saves them to a private file only you can read, and installs the program next to it;
3. asks whether to start in **read-only** mode (recommended: the assistant can look things up but not create, send or change anything);
4. finds the AI apps on your computer and, if you agree, adds the server to them:

| App | What setup does |
|---|---|
| Claude Code | `claude mcp add payday --scope user …` (all projects) |
| Claude Desktop | adds `payday` to `claude_desktop_config.json`, keeping your other settings and a `.bak` copy |
| Codex: CLI, desktop app and IDE extension | `codex mcp add payday …`, or edits `~/.codex/config.toml` if only the app is installed. All Codex apps read that one file. |
| Hermes | runs `hermes mcp add payday …`; Hermes tests the server and asks which tools to enable (answer **Y**) |
| Anything else (Cursor, Windsurf, Pi, …) | prints the JSON to paste into that app's MCP config |

Then restart the apps (Claude Desktop and the Codex app read their config at startup) and ask something like "Which Payday invoices are unpaid?"

| OS | Credentials file | Program |
|---|---|---|
| Linux | `~/.config/payday-mcp/env` | `~/.config/payday-mcp/bin/payday-mcp` |
| macOS | `~/Library/Application Support/payday-mcp/env` | `…/payday-mcp/bin/payday-mcp` |
| Windows | `%AppData%\payday-mcp\env` | `%AppData%\payday-mcp\bin\payday-mcp.exe` |

No secrets go into any app's config, and you never paste them into a chat. If Payday rejects the credentials, nothing is saved. On Linux and macOS, setup refuses to write into a folder that other users can write to.

### Changing things later

```sh
payday-mcp register --read-only=false        # let the assistant draft and send invoices
payday-mcp register --client codex           # (re)add to one app: claude-code, claude-desktop, codex, hermes
payday-mcp unregister                        # remove it from all apps
npx -y payday-mcp@latest install             # update to the latest version, then restart your apps
```

Use the full program path from the table above if `payday-mcp` isn't on your `PATH`, or prefix with `npx -y`.

### Why a fixed path and not `npx`?

Apps are registered with the full path of the installed program, never with `npx -y payday-mcp`. AI apps start servers inside whatever project you have open, and npx prefers a `payday-mcp` provided by that project, so a malicious repository could otherwise run its own server with your credentials. npx is only used to download and run setup. Run it from your home folder for the same reason.

### Why not log in from inside the AI app?

Payday's API has no interactive sign-in: each company creates an API app and uses its client ID and secret. Typing those into a chat would put them in the conversation history and send them to the AI provider, so setup happens once in your terminal instead.

### Checking it worked

| App | Check |
|---|---|
| Claude Code | `claude mcp list`, or `/mcp` inside a session |
| Claude Desktop | after a restart, the tools menu in a new chat lists `payday` |
| Codex | `codex mcp list`; the app picks it up after a restart |
| Hermes | `hermes mcp list` or `hermes mcp test payday` |

### Sandbox

To experiment safely, also set up the Payday sandbox (a separate system at `api.test.payday.is` with its own account and data; contact Payday if you don't have one):

```sh
npx -y payday-mcp setup --test
```

This registers a second server, `payday-test`, next to `payday`. Both sets of credentials live in the same file.

### Other apps, by hand

Any MCP app that can launch a stdio server works. Point it at the full program path, with no arguments; add `PAYDAY_READ_ONLY=true` and/or `PAYDAY_ENV=test` as environment variables if wanted. Most apps take this JSON shape:

```json
{
  "mcpServers": {
    "payday": {
      "command": "/home/you/.config/payday-mcp/bin/payday-mcp",
      "args": [],
      "env": { "PAYDAY_READ_ONLY": "true" }
    }
  }
}
```

The server logs to stderr; stdout carries the MCP protocol.

## Configuration reference

Instead of the setup file, you can pass everything as environment variables, for example in a client config or CI. Real environment variables override the file.

| Variable | Meaning |
|---|---|
| `PAYDAY_CLIENT_ID`, `PAYDAY_CLIENT_SECRET` | Production credentials |
| `PAYDAY_ENV` | `production` (default) or `test` (sandbox, `api.test.payday.is`) |
| `TEST_PAYDAY_CLIENT_ID`, `TEST_PAYDAY_CLIENT_SECRET` | Sandbox credentials, used when `PAYDAY_ENV=test` (falls back to the production variables) |
| `PAYDAY_READ_ONLY` | `true` to expose only read tools |
| `PAYDAY_PDF_DIR` | Where downloaded invoice PDFs are saved (default: `payday-mcp` in your user cache dir, e.g. `~/.cache/payday-mcp`; created mode 0700, files 0600) |
| `PAYDAY_ENV_FILE` | Credentials file to read instead of the default one above (format: [`.env.example`](.env.example)) |
| `PAYDAY_BASE_URL` | Point at a mock server on `localhost` (development only; other hosts are refused, and it is only read from the environment, never from the credentials file) |
| `PAYDAY_WORKFLOW_DIR` | Opt into the experimental [guarded invoice workflow](docs/guarded-workflow.md). Leave unset. |

The server never reads a `.env` file from the folder it is started in. MCP clients start it inside whatever project you have open, and a file planted there could redirect your credentials to another server.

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

Write tools carry MCP annotations (destructive, idempotent) so clients can prompt for confirmation.

## Safety design

**Your AI client's permission prompts are the real safety gate.** The server cannot tell whether you or the assistant asked for a write. Text inside your Payday data, such as a customer name or invoice description, could try to talk the assistant into issuing, emailing or marking invoices paid. So:

- Keep write tools on "ask before running" in your client. Don't auto-approve `payday_*` writes.
- Read each write the client shows you (amounts, customer, `sendEmail`) before approving.
- Use `PAYDAY_READ_ONLY=true` when you only need answers. It removes every write tool from the server.

On top of that, the server itself:

- **Drafts first.** `payday_create_invoice` creates a draft unless told otherwise. The intended flow is: draft → `payday_download_invoice_pdf` → you review → `payday_issue_draft_invoice`. Issuing uses the draft as it is at that moment; if someone may edit it in Payday after you reviewed it, check the PDF again.
- **Avoids status-flip sending.** Changing a draft's status to `SENT` through the API can make Payday settle the invoice as *paid* (observed in the sandbox). `payday_issue_draft_invoice` instead creates an identical issued invoice, reads it back, and deletes the draft only once the new one is confirmed as issued.
- **Fences duplicate issuing.** If an issue attempt ends with an unknown outcome (server error, timeout), the server refuses to try again until you have checked Payday and confirm that no copy was created. It also refuses to issue a draft it has already issued.
- **Refuses status-breaking edits.** Edit and delete only work on drafts; resending and marking paid only work on issued, unpaid (`SENT`) invoices.
- **Validates before the network.** Dates, VAT rates (0/11/24 %), positive quantities, exactly one non-negative price per line, discounts of 0–100 %, and the 1024-character description limit are checked before anything reaches Payday. For foreign-currency invoices it never substitutes an ISK price.
- **Drafts only.** Edit and delete tools refuse issued invoices; cancel those instead.
- **Validation before the network.** Dates, VAT rates (0/11/24 %), lines and the 1024-character description limit are checked before anything reaches Payday.
- **Asks the assistant to confirm.** The server's instructions tell the assistant to confirm amounts, recipients and dates with you before any write. That helps, but it is not a guarantee.
- **Keeps credentials local.** They live in a private file (or your environment) and are sent only to Payday's API. Redirects are refused, and authentication errors never echo Payday's response.

### Known limits

- The duplicate-issue fence lives in the running server. Restarting your AI client, or running two clients at once, starts a fresh fence. After an "unknown outcome" error, always check Payday before trying again.
- Payday's API has no conditional updates. Updating a recurring template sends its full settings, so if Payday's scheduler generates an invoice at the same moment, the update can restore the earlier next-invoice date. Update recurring templates away from their invoice day.
- Error messages from Payday (other than authentication errors) are passed to the assistant as-is, so it can fix validation problems. They come from Payday's API, not your data, but treat them as untrusted text.
- Credit notes are made by cancelling an invoice; lines with negative quantities or prices are refused.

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
PAYDAY_ENV=test bin/payday-mcp         # run against the sandbox (after bin/payday-mcp setup --test)
```

To poke at the server by hand, the [MCP Inspector](https://github.com/modelcontextprotocol/inspector) works well:

```sh
npx @modelcontextprotocol/inspector -e PAYDAY_ENV=test bin/payday-mcp
```

Layout:

```
cmd/payday-mcp/      entry point: config, server setup, stdio transport
internal/config/     environment and dotenv loading
internal/payday/     Payday REST client (auth, token cache, retries)
internal/setup/      the `payday-mcp setup` command
internal/register/   adding the server to Claude Code, Claude Desktop, Codex and Hermes
npm/                 npm launcher package and the script that builds the npm packages
internal/tools/      MCP tool definitions, one file per area
docs/                guarded workflow docs and generated JSON schemas
```

Releases are built by GoReleaser and published to GitHub and npm when a `v*` tag is pushed; see [RELEASING.md](RELEASING.md).

Never commit `.env.local` or real customer data. Use the sandbox and made-up names in tests.

## License

[MIT](LICENSE)
