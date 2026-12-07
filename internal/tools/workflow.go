package tools

// Opt-in guarded lane. No delivery flags are interpreted as transport receipts.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type workflowArgs struct {
	Action    string         `json:"action" jsonschema:"prepare, review, or execute"`
	RequestID string         `json:"requestId" jsonschema:"stable unique business request ID; reuse on every retry"`
	Invoice   *workflowInput `json:"invoice,omitempty" jsonschema:"only for prepare"`
	Approval  string         `json:"approval,omitempty" jsonschema:"execute only: exact ISSUE AND SEND <reviewHash> copied from explicit user approval"`
}
type workflowInput struct {
	CustomerID   string      `json:"customerId"`
	Lines        []LineInput `json:"lines"`
	Currency     string      `json:"currency,omitempty"`
	InvoiceDate  string      `json:"invoiceDate,omitempty"`
	DueDate      string      `json:"dueDate,omitempty"`
	FinalDueDate string      `json:"finalDueDate,omitempty"`
	Reference    string      `json:"reference,omitempty"`
	Description  string      `json:"description,omitempty"`
}

// Trusted administrator-maintained file, NOT caller/tool input. Sources must be
// independently checked before configuring, not invented by the assistant.
type workflowPolicy struct {
	CompanyID string                            `json:"companyId"`
	Customers map[string]workflowCustomerPolicy `json:"customers"`
}
type workflowCustomerPolicy struct {
	Name                  string   `json:"name"`
	SSN                   string   `json:"ssn,omitempty"`
	ForeignSSN            string   `json:"foreignSsn,omitempty"`
	Country               string   `json:"country"`
	Emails                []string `json:"verifiedBillingEmails"`
	VerificationReference string   `json:"verificationReference"`
	XMLCapable            *bool    `json:"xmlCapable"`
	ClaimCapable          *bool    `json:"claimCapable"`
}
type workflowCustomer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SSN        string `json:"ssn"`
	ForeignSSN string `json:"foreignSsn"`
	Country    string `json:"country"`
	Email      string `json:"email"`
	Archived   bool   `json:"archived"`
	XML        bool   `json:"sendElectronicInvoices"`
}
type workflowChannel struct {
	Required bool     `json:"required"`
	Status   string   `json:"status"` // verified, unknown, failed, not_applicable
	Evidence []string `json:"evidence"`
}
type workflowRecord struct {
	Version      int                        `json:"version"`
	RequestID    string                     `json:"requestId"`
	InputHash    string                     `json:"inputHash"`
	PolicyHash   string                     `json:"policyHash"`
	CustomerHash string                     `json:"customerHash"`
	State        string                     `json:"state"`
	Complete     bool                       `json:"complete"`
	DraftID      string                     `json:"draftId,omitempty"`
	IssuedID     string                     `json:"issuedInvoiceId,omitempty"`
	ReviewHash   string                     `json:"reviewHash,omitempty"`
	DraftHash    string                     `json:"draftHash,omitempty"`
	PDFHash      string                     `json:"pdfHash,omitempty"`
	PDFPath      string                     `json:"pdfPath,omitempty"`
	Payload      map[string]any             `json:"payload"`
	Customer     workflowCustomer           `json:"customer"`
	Channels     map[string]workflowChannel `json:"channels"`
	Note         string                     `json:"note"`
}

var workflowID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{7,79}$`)
var guid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func digest(v any) string         { b, _ := json.Marshal(v); return bytesDigest(b) }
func bytesDigest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// Atomic durable journal replacement. Directory fsync makes rename survive a
// crash; any persistence error aborts before the next remote mutation.
func workflowSave(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return workflowAtomic(path, b)
}

func workflowAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".workflow-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func workflowPrivate(path string, directory bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || st.IsDir() != directory || st.Mode().Perm()&0077 != 0 {
		return errors.New("workflow files/directories must be private and not symlinks")
	}
	return nil
}
func billingEmails(s string) ([]string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("billing email contains newline")
	}
	list := strings.Split(s, ",")
	out := []string{}
	seen := map[string]bool{}
	for _, s := range list {
		s = strings.TrimSpace(s)
		a, e := mail.ParseAddress(s)
		if e != nil || a.Address != s || a.Name != "" || !strings.Contains(s, "@") {
			return nil, errors.New("billing email must contain plain comma-separated addresses")
		}
		s = strings.ToLower(s)
		if seen[s] {
			return nil, errors.New("duplicate billing recipient")
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, nil
}
func (d *deps) workflowCustomerCheck(ctx context.Context, id string, p workflowPolicy) (workflowCustomer, workflowCustomerPolicy, error) {
	var c workflowCustomer
	cp, ok := p.Customers[id]
	if !ok {
		return c, cp, errors.New("customer has no independently verified billing policy")
	}
	if !guid.MatchString(id) || !guid.MatchString(p.CompanyID) {
		return c, cp, errors.New("customer/company must be GUIDs")
	}
	var company idDoc
	if err := d.c.JSON(ctx, "GET", "/companies/me", nil, nil, &company); err != nil {
		return c, cp, errors.New("company verification unavailable")
	}
	if company.ID != p.CompanyID {
		return c, cp, errors.New("wrong Payday company")
	}
	if err := d.c.JSON(ctx, "GET", "/customers/"+pathID(id), nil, nil, &c); err != nil {
		return c, cp, errors.New("customer verification unavailable")
	}
	if c.ID != id || c.Name == "" || c.Name != cp.Name || c.Archived || c.SSN != cp.SSN || c.ForeignSSN != cp.ForeignSSN || c.Country == "" || c.Country != cp.Country {
		return c, cp, errors.New("customer legal identity/country mismatch or archived")
	}
	domestic := strings.EqualFold(c.Country, "IS")
	if domestic && (len(c.SSN) != 10 || strings.Trim(c.SSN, "0123456789") != "") {
		return c, cp, errors.New("domestic customer requires Icelandic kennitala")
	}
	if !domestic && c.SSN != "" {
		return c, cp, errors.New("foreign customer identity is incomplete/contradictory")
	}
	got, err := billingEmails(c.Email)
	if err != nil {
		return c, cp, err
	}
	expected, err := billingEmails(strings.Join(cp.Emails, ","))
	if err != nil || cp.VerificationReference == "" || digest(got) != digest(expected) {
		return c, cp, errors.New("billing recipients are not independently verified or changed")
	}
	if cp.XMLCapable == nil || cp.ClaimCapable == nil {
		return c, cp, errors.New("XML/claim capability must be verified by administrator")
	}
	exempt := !domestic && !*cp.XMLCapable
	if !exempt && (!*cp.XMLCapable || !c.XML || !*cp.ClaimCapable) {
		return c, cp, errors.New("required XML and bank claim capability/configuration missing")
	}
	return c, cp, nil
}
func (d *deps) workflowPayload(ctx context.Context, in workflowInput, cp workflowCustomerPolicy) (map[string]any, error) {
	if len(in.Lines) == 0 {
		return nil, errors.New("at least one line required")
	}
	var vats []float64
	var currencies []struct {
		Code string `json:"code"`
	}
	if err := d.c.JSON(ctx, "GET", "/general/vat", nil, nil, &vats); err != nil {
		return nil, errors.New("VAT contract unavailable")
	}
	if err := d.c.JSON(ctx, "GET", "/general/currency", nil, nil, &currencies); err != nil {
		return nil, errors.New("currency contract unavailable")
	}
	if in.Currency == "" {
		in.Currency = "ISK"
	}
	in.Currency = strings.ToUpper(in.Currency)
	found := false
	for _, c := range currencies {
		if c.Code == in.Currency {
			found = true
		}
	}
	if !found {
		return nil, errors.New("unsupported currency")
	}
	for i, l := range in.Lines {
		if err := l.validate(i); err != nil {
			return nil, err
		}
		if l.Quantity <= 0 || math.IsNaN(l.Quantity) || math.IsInf(l.Quantity, 0) || l.DiscountPercentage < 0 || l.DiscountPercentage > 100 || math.IsNaN(l.DiscountPercentage) || math.IsInf(l.DiscountPercentage, 0) {
			return nil, errors.New("invalid quantity/discount")
		}
		if (l.UnitPriceExcludingVat == nil) == (l.UnitPriceIncludingVat == nil) {
			return nil, errors.New("give exactly one unit price basis")
		}
		price := l.UnitPriceExcludingVat
		if price == nil {
			price = l.UnitPriceIncludingVat
		}
		if *price < 0 || math.IsNaN(*price) || math.IsInf(*price, 0) {
			return nil, errors.New("invalid price")
		}
		ok := false
		for _, v := range vats {
			if v == l.VatPercentage {
				ok = true
			}
		}
		if !ok {
			return nil, errors.New("unsupported VAT")
		}
	}
	if in.InvoiceDate == "" {
		in.InvoiceDate = d.opts.Today().Format("2006-01-02")
	}
	if in.DueDate == "" {
		if err := validDate("invoiceDate", in.InvoiceDate); err != nil {
			return nil, err
		}
		in.DueDate = addDays(in.InvoiceDate, 14)
	}
	if in.FinalDueDate == "" {
		in.FinalDueDate = in.DueDate
	}
	required := strings.EqualFold(cp.Country, "IS") || *cp.XMLCapable
	sp := invoiceSpec{CustomerID: in.CustomerID, Lines: in.Lines, Currency: in.Currency, InvoiceDate: in.InvoiceDate, DueDate: in.DueDate, FinalDueDate: in.FinalDueDate, Reference: in.Reference, Description: in.Description, CreateClaim: required, CreateElectronicInvoice: &required}
	b, e := sp.payload()
	if e != nil {
		return nil, e
	}
	b["sendEmail"] = true
	return b, nil
}
func initialChannels(required bool) map[string]workflowChannel {
	m := map[string]workflowChannel{}
	for _, name := range []string{"email", "xml", "bankClaim"} {
		r := required || name == "email"
		s := "unknown"
		e := []string{"no independently verified transport receipt"}
		if !r {
			s = "not_applicable"
			e = []string{"verified foreign customer without XML capability; policy exemption"}
		}
		m[name] = workflowChannel{r, s, e}
	}
	return m
}
func workflowComplete(ch map[string]workflowChannel) bool {
	if len(ch) != 3 {
		return false
	}
	for _, name := range []string{"email", "xml", "bankClaim"} {
		c, ok := ch[name]
		if !ok || len(c.Evidence) == 0 || (c.Required && c.Status != "verified") || (!c.Required && c.Status != "not_applicable") {
			return false
		}
	}
	return ch["email"].Required
}
func (d *deps) workflowSnapshot(ctx context.Context, r *workflowRecord) (string, string, []byte, error) {
	var doc map[string]any
	if err := d.c.JSON(ctx, "GET", "/invoices/"+pathID(r.DraftID), url.Values{"include": {"lines"}}, nil, &doc); err != nil {
		return "", "", nil, errors.New("draft readback unavailable")
	}
	customer, ok := doc["customer"].(map[string]any)
	if !ok || customer["id"] != r.Customer.ID || doc["id"] != r.DraftID || doc["status"] != "DRAFT" {
		return "", "", nil, errors.New("draft identity/status mismatch")
	}
	// Verify the PDF's draft represents the exact approved business terms rather
	// than assuming the create response or a PDF header establishes that.
	b, _ := json.Marshal(doc)
	var typed invoiceDoc
	if json.Unmarshal(b, &typed) != nil {
		return "", "", nil, errors.New("invalid draft contract")
	}
	if err := workflowTermsMatch(r.Payload, typed); err != nil {
		return "", "", nil, err
	}
	pdf, e := d.c.Do(ctx, "GET", "/invoices/"+pathID(r.DraftID)+"/pdf", nil, nil)
	if e != nil || !strings.HasPrefix(string(pdf), "%PDF-") {
		return "", "", nil, errors.New("draft PDF unavailable/invalid")
	}
	return digest(doc), bytesDigest(pdf), pdf, nil
}
func (d *deps) invoiceWorkflow(ctx context.Context, a workflowArgs) (*workflowRecord, error) {
	if !workflowID.MatchString(a.RequestID) {
		return nil, errors.New("requestId must be 8-80 safe alphanumeric/_/- characters")
	}
	if a.Action != "prepare" && a.Action != "review" && a.Action != "execute" {
		return nil, errors.New("action must be prepare, review or execute")
	}
	if (a.Action == "prepare") != (a.Invoice != nil) || (a.Action != "execute" && a.Approval != "") {
		return nil, errors.New("invoice is prepare-only; approval is execute-only")
	}
	dir := d.opts.WorkflowDir
	if !filepath.IsAbs(dir) {
		return nil, errors.New("workflow directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := workflowPrivate(dir, true); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err = workflowPrivate(lock.Name(), false); err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("workflow busy; retry same request ID")
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	path := filepath.Join(dir, a.RequestID+".json")
	var r workflowRecord
	raw, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if exists {
		if err = workflowPrivate(path, false); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &r) != nil || r.Version != 1 || r.RequestID != a.RequestID {
			return nil, errors.New("invalid journal; manual reconciliation required")
		}
		if a.Invoice != nil && r.InputHash != digest(a.Invoice) {
			return nil, errors.New("request ID reused with different input")
		}
		// The durable intent is a permanent no-retry fence, even after process crash.
		if r.State != "draft_created" && r.State != "review_ready" {
			return &r, nil
		}
		if a.Action == "prepare" {
			return &r, nil
		}
	} else if a.Action != "prepare" {
		return nil, errors.New("unknown request ID")
	}
	policyPath := filepath.Join(dir, "policy.json")
	if err = workflowPrivate(policyPath, false); err != nil {
		return nil, errors.New("private administrator policy.json required")
	}
	policyRaw, err := os.ReadFile(policyPath)
	if err != nil {
		return nil, err
	}
	var policy workflowPolicy
	if json.Unmarshal(policyRaw, &policy) != nil {
		return nil, errors.New("invalid administrator policy")
	}
	ph := bytesDigest(policyRaw)
	customerID := r.Customer.ID
	if !exists {
		customerID = a.Invoice.CustomerID
	}
	c, cp, err := d.workflowCustomerCheck(ctx, customerID, policy)
	if err != nil {
		return nil, err
	}
	if exists && (r.PolicyHash != ph || r.CustomerHash != digest(c)) {
		return nil, errors.New("policy/customer changed; new review request required")
	}
	if !exists {
		payload, e := d.workflowPayload(ctx, *a.Invoice, cp)
		if e != nil {
			return nil, e
		}
		// Detect exact repeated business inputs even under a fresh request ID.
		entries, e := os.ReadDir(dir)
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == "policy.json" {
				continue
			}
			b, e := os.ReadFile(filepath.Join(dir, entry.Name()))
			if e != nil {
				return nil, e
			}
			var old workflowRecord
			if json.Unmarshal(b, &old) != nil {
				return nil, errors.New("unreadable prior journal; refusing dedup bypass")
			}
			if digest(old.Payload) == digest(payload) {
				return nil, fmt.Errorf("duplicate business invoice; use original requestId %s", old.RequestID)
			}
		}
		r = workflowRecord{Version: 1, RequestID: a.RequestID, InputHash: digest(a.Invoice), PolicyHash: ph, CustomerHash: digest(c), Customer: c, Payload: payload, Channels: initialChannels(payload["createClaim"].(bool)), State: "prepare_intent", Note: "draft write outcome unknown until receipt; never replay"}
		if e = workflowSave(path, &r); e != nil {
			return nil, e
		}
		draft := map[string]any{}
		for k, v := range payload {
			draft[k] = v
		}
		draft["status"] = "DRAFT"
		draft["sendEmail"] = false
		draft["createClaim"] = false
		draft["createElectronicInvoice"] = false
		var id idDoc
		if e = d.c.JSONOnce(ctx, "POST", "/invoices", nil, draft, &id); e != nil || !guid.MatchString(id.ID) {
			r.State = "prepare_unknown"
			r.Note = "draft creation ambiguous; reconcile by request and customer; do not retry or use a new ID"
		} else {
			r.DraftID = id.ID
			r.State = "draft_created"
			r.Note = "draft only; use review to obtain PDF and exact approval hash"
		}
		if e = workflowSave(path, &r); e != nil {
			return nil, e
		}
		return &r, nil
	}
	// Revalidate persisted routing as well as the live recipient. A damaged
	// journal must not mint a new review for a different customer or weakened
	// channel policy. Marshaling handles both initial and decoded map types.
	required := strings.EqualFold(cp.Country, "IS") || *cp.XMLCapable
	if digest(r.Payload["customer"]) != digest(idDoc{ID: c.ID}) || r.Payload["sendEmail"] != true || r.Payload["createClaim"] != required || r.Payload["createElectronicInvoice"] != required {
		return nil, errors.New("persisted customer/channel policy mismatch; manual reconciliation required")
	}
	dh, pdfh, pdf, err := d.workflowSnapshot(ctx, &r)
	if err != nil {
		return nil, err
	}
	if a.Action == "review" {
		r.DraftHash = dh
		r.PDFHash = pdfh
		r.PDFPath = filepath.Join(dir, a.RequestID+".pdf")
		if err = workflowAtomic(r.PDFPath, pdf); err != nil {
			return nil, err
		}
		r.ReviewHash = digest([]any{r.RequestID, r.Payload, r.CustomerHash, r.PolicyHash, dh, pdfh})
		r.State = "review_ready"
		r.Note = "Review PDF, exact payload and recipients. Explicit approval must be: ISSUE AND SEND " + r.ReviewHash + ". A separate issued invoice will be created; retained draft is never automatically deleted."
		if err = workflowSave(path, &r); err != nil {
			return nil, err
		}
		return &r, nil
	}
	if r.State != "review_ready" || a.Approval != "ISSUE AND SEND "+r.ReviewHash || r.ReviewHash == "" {
		return nil, errors.New("exact user approval of current review required")
	}
	if dh != r.DraftHash || pdfh != r.PDFHash {
		return nil, errors.New("draft/PDF changed since review; review again")
	}
	if r.ReviewHash != digest([]any{r.RequestID, r.Payload, r.CustomerHash, r.PolicyHash, dh, pdfh}) {
		return nil, errors.New("approval no longer binds current invoice/customer; review again")
	}
	// Dates are frozen in the reviewed payload; never silently roll them forward.
	r.State = "issue_intent"
	r.Note = "issuance outcome unknown; one-shot intent prevents any retry"
	if err = workflowSave(path, &r); err != nil {
		return nil, err
	}
	var issued struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err = d.c.JSONOnce(ctx, "POST", "/invoices", nil, r.Payload, &issued); err != nil || !guid.MatchString(issued.ID) || issued.ID == r.DraftID || issued.Status != "SENT" {
		r.State = "issue_unknown"
		r.Note = "ambiguous issue write; replacement invoice may exist. Reconcile manually, no automatic retry/resend/delete"
		if guid.MatchString(issued.ID) {
			r.Note += "; response invoice ID for reconciliation (not proof of issuance): " + issued.ID
		}
	} else {
		r.IssuedID = issued.ID
		r.State = "delivery_unverified"
		r.Note = "Payday acknowledged replacement ID; delivery NOT verified. SENT/sentDate/createElectronicInvoice/sendEmail are not transport receipts. Draft retained; do not issue it separately."
	}
	// Current API contract has no verified recipient/channel receipt endpoint.
	// Never accept client-supplied evidence or infer delivery from flags.
	r.Complete = workflowComplete(r.Channels)
	if err = workflowSave(path, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
func registerWorkflow(s *mcp.Server, d *deps) {
	if d.opts.ReadOnly {
		return
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        "payday_invoice_workflow",
		Description: "Single guarded lane: prepare draft, review PDF/payload/verified recipients, execute only with exact explicit user approval. Reuse requestId on retry. Unknown delivery is never complete. No caller-controlled email/XML/claim flags.",
		Annotations: &mcp.ToolAnnotations{Title: "Guarded invoice workflow", OpenWorldHint: boolPtr(true)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a workflowArgs) (*mcp.CallToolResult, *workflowRecord, error) {
		r, e := d.invoiceWorkflow(ctx, a)
		return nil, r, e
	})
}

// Compare against API's ex-VAT price contract; foreign* prices are mandatory
// for non-ISK, never silently fall back to the accounting-converted ISK value.
func workflowTermsMatch(payload map[string]any, doc invoiceDoc) error {
	bad := errors.New("draft terms do not match request; reconcile before review")
	if doc.CurrencyCode != payload["currencyCode"] || day(doc.InvoiceDate) != payload["invoiceDate"] || day(doc.DueDate) != payload["dueDate"] || day(doc.FinalDueDate) != payload["finalDueDate"] {
		return bad
	}
	for key, value := range map[string]string{"reference": str(doc.Reference), "description": str(doc.Description)} {
		want, _ := payload[key].(string)
		if value != want {
			return bad
		}
	}
	if doc.Payor != nil && doc.Payor.ID != doc.Customer.ID {
		return bad
	}
	raw, _ := json.Marshal(payload["lines"])
	var want []LineInput
	if json.Unmarshal(raw, &want) != nil || len(want) != len(doc.Lines) {
		return bad
	}
	for i, w := range want {
		l := doc.Lines[i]
		price := l.UnitPriceExcludingVat
		if doc.CurrencyCode != "ISK" {
			price = l.ForeignUnitPriceExcludingVat
		}
		if price == nil {
			return bad
		}
		expected := w.UnitPriceExcludingVat
		if expected == nil {
			v := *w.UnitPriceIncludingVat / (1 + w.VatPercentage/100)
			expected = &v
		}
		// Only floating-point representation tolerance, not a business-price tolerance.
		if math.Abs(*price-*expected) > 1e-8 || l.Description != w.Description || str(l.Comment) != w.Comment || l.Quantity != w.Quantity || l.VatPercentage != w.VatPercentage || l.DiscountPercentage != w.DiscountPercentage || str(l.SKU) != w.SKU || str(l.ProductID) != w.ProductID {
			return bad
		}
	}
	return nil
}
