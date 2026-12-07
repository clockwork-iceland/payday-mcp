# Guarded invoice workflow (experimental, opt-in)

> **Status:** experimental. This lane has only been exercised against mocked HTTP/MCP tests, never against live Payday issuance. Leave it off unless you have read this whole page and tested it in the Payday sandbox first. It runs on Linux and macOS only; on Windows it refuses every request.

Set **the actual process environment** `PAYDAY_WORKFLOW_DIR=/absolute/private/path` to opt into `payday_invoice_workflow`. This setting currently comes from `os.Getenv`, not `PAYDAY_ENV_FILE`. Empty/unset preserves legacy behavior. In an opted-in process, all legacy finance/customer/recurring writes are removed, leaving read tools and this single guarded write lane. `PAYDAY_READ_ONLY=true` also removes the workflow tool. This does not restrict other MCP registrations, Payday UI/API clients, or previously active recurring templates.

## Trusted policy and channel enforcement

An administrator must independently verify legal identity, billing recipients and channel capability, then maintain `<PAYDAY_WORKFLOW_DIR>/policy.json`. Keep the directory mode `0700` and policy/journals/PDFs mode `0600`, outside Git, on a durable local filesystem; policy and state paths must not be symlinks. Do not put credentials in this file. Illustrative **fake** policy, not an approved customer:

```json
{
  "companyId": "22222222-2222-4222-8222-222222222222",
  "customers": {
    "11111111-1111-4111-8111-111111111111": {
      "name": "MOCK Billing Customer",
      "ssn": "1234567890",
      "country": "IS",
      "verifiedBillingEmails": ["billing@example.invalid"],
      "verificationReference": "REPLACE with independently checked billing instructions and capability evidence",
      "xmlCapable": true,
      "claimCapable": true
    }
  }
}
```

Live company/customer readback must match the policy: company/customer GUID, name, country, kennitala/foreign ID, non-archived status and exact normalized comma-separated recipient list. Empty/unverified/changed email blocks **all** customers. A policy reference is an administrator assertion, not automatic independent verification by this server.

- **Every issuance:** `sendEmail=true`, directed by Payday's freshly checked customer email. The caller cannot override recipients or channel flags.
- **Domestic (`IS`):** Icelandic kennitala, verified XML and bank-claim capability, and the customer's `sendElectronicInvoices=true` setting are mandatory. Issuance requests both `createElectronicInvoice=true` and `createClaim=true`; missing capability blocks before any draft write.
- **Foreign with XML capability:** XML and bank claim are also required.
- **Foreign without XML capability:** explicit administrator `xmlCapable=false` exempts XML and bank claim together. Both flags are false; email is still mandatory. `claimCapable` must still be explicitly recorded, even when false. Foreign VAT/company ID is optional, but if provided must match the policy; foreign customers cannot carry an Icelandic kennitala.

## Minimal input and exact approval

Call `payday_invoice_workflow` with:

```json
{
  "action": "prepare",
  "requestId": "example-service-2026-11",
  "invoice": {
    "customerId": "11111111-1111-4111-8111-111111111111",
    "lines": [{
      "description": "Service",
      "quantity": 1,
      "unitPriceExcludingVat": 100,
      "vatPercentage": 24
    }]
  }
}
```

Defaults: ISK, today, due date +14 days, final due date equal to due date. Optional `currency`, `invoiceDate`, `dueDate`, `finalDueDate`, `reference`, `description`; line comments/discount/SKU/product ID use the existing invoice-line schema. Give exactly one VAT-inclusive or VAT-exclusive price. Currency/VAT are checked against reference endpoints and local supported VAT rates; quantities/prices/discounts/dates are validated. A stable descriptive reference and explicit dates are recommended for business deduplication.

1. **Prepare** creates only a `DRAFT`, with email/XML/claim flags all false. The returned `payload` describes the future issuance, not draft side effects.
2. **Review:** `{"action":"review","requestId":"example-service-2026-11"}`. Fetches and checks draft identity/status and all supported business terms, writes a private PDF, and returns `reviewHash`, `pdfPath`, exact issuance `payload`, customer and channel status. Non-ISK line comparisons require `foreignUnitPriceExcludingVat`, never the converted ISK price.
3. Show the PDF, terms, recipients and required channels to the user. Only after their explicit approval, execute `{"action":"execute","requestId":"example-service-2026-11","approval":"ISSUE AND SEND <reviewHash>"}` with the literal returned hash substituted. The server rechecks policy/customer, draft/PDF and the complete approval binding. Changed terms/customer/policy/PDF fail closed. The token is a content-binding confirmation, **not** authenticated proof a human approved; the calling assistant/UI must obtain real approval rather than inventing it.
4. Execution creates a separate replacement invoice using the frozen reviewed payload. It does not status-flip, delete the draft, or silently change dates. Retained drafts must not be issued separately. Only a new GUID and `SENT` response acknowledge issuance; other statuses are ambiguous and require reconciliation, not retry.

Generated MCP input/output schemas are in [`docs/workflow/input.schema.json`](workflow/input.schema.json) and [`docs/workflow/output.schema.json`](workflow/output.schema.json). Unknown input properties, including recipient/flag/evidence overrides, are rejected by the SDK schema.

## Durable deduplication and honest evidence

Each stable `requestId` (8–80 alphanumeric/underscore/hyphen characters, starting alphanumeric) owns a durable journal. Reuse it on every retry. A process-wide filesystem lock, atomic replacement, file/directory fsync and a persisted intent **before** each non-idempotent POST fence ambiguous outcomes after crashes. The special HTTP write path performs no 401 replay or redirects. Repeated exact normalized issuance payloads under a new request ID are also blocked. This is a local at-most-once attempt fence, not a provider exactly-once transaction.

States include `draft_created`, `review_ready`, `prepare_intent`/`prepare_unknown`, `issue_intent`/`issue_unknown`, and `delivery_unverified`. Intent/unknown/terminal states never automatically replay a write. Lost responses, HTTP errors, malformed/empty responses or failed persistence may mean a remote write happened. Reconcile in Payday using the journal/customer/reference; **do not delete state, invent a fresh ID, resend or issue the retained draft** to get past the fence. Preserve journals and PDFs in backups and never share one state directory across different companies/environments.

Structured output has `complete`, `state`, draft/replacement IDs and `channels.email`, `channels.xml`, `channels.bankClaim`; each channel carries `required`, `status` and `evidence`. Required channels remain `unknown`, with evidence saying no independently verified transport receipt is available. Exempt channels are `not_applicable`. `SENT`, `sentDate`, `sendEmail`, `createElectronicInvoice` and `createClaim` are **not delivery evidence**. The workflow accepts no caller-provided receipts and currently has no verified provider receipt adapter: **successful issuance always remains `complete=false` / `delivery_unverified`**, not delivered. There is no automatic resend or reconciliation mutation.

## Limits and activation

- Only local mocked HTTP/MCP behavior has been exercised for this lane. Existing code supplies the `/companies/me`, `/customers/{id}`, `/general/vat`, `/general/currency`, `/invoices` and PDF contracts; no live issuance/channel delivery was tested so far. Backend changes, inclusive-price rounding or regenerated nonidentical PDF bytes can block review/execute rather than weakening approval.
- Administrator policy is the trust root. Local permissions/hashes do not protect against a malicious same-user process. State must remain intact on one local filesystem with working flock/fsync; no multi-host coordination or remote transactional lock is provided.
- Deduplication is exact normalized payload equality, not fuzzy business-intent matching. Different references/dates/prices can represent duplicates not detected here; omitted dates resolve at preparation time. It cannot find invoices issued through another client or restore lost state.
- Recipient changes between final readback and Payday's POST are a residual backend race: there is no conditional customer-version transaction or per-invoice recipient pinning in the existing API contract. Require operational control of customer changes during issuance. Capability checks are policy/configuration assertions, not transport acceptance.
- To activate: independently verify the company/customer policy and capability evidence, provision private durable state outside Git, build a separately named candidate, set `PAYDAY_WORKFLOW_DIR` explicitly in the intended MCP process environment, and ensure no unguarded duplicate registration remains. Validate schemas/tool inventory first, and test in the Payday sandbox (`PAYDAY_ENV=test`) before pointing it at production.

