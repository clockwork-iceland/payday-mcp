package tools

import (
	"strings"
	"testing"
)

// Regression tests for the pre-release adversarial review.

func TestIssueDraftKeepsDraftWhenReplacementIsNotConfirmed(t *testing.T) {
	for name, resp := range map[string]string{
		"empty object":   `{}`,
		"same id":        `{"id":"draft1","status":"SENT"}`,
		"still a draft":  `{"id":"other","status":"DRAFT"}`,
		"missing status": `{"id":"other"}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakePayday{routes: map[string]string{
				"GET /invoices/draft1":    eurDraft,
				"POST /invoices":          resp,
				"DELETE /invoices/draft1": "",
			}}
			cs := connect(t, fake, Options{})
			out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false})
			if !isErr {
				t.Fatalf("expected an error, got %s", out)
			}
			if len(fake.find("DELETE", "/invoices/draft1")) != 0 {
				t.Fatal("draft deleted although the replacement was not confirmed")
			}
		})
	}
}

func TestIssueDraftDoesNotReplayAfterAmbiguousFailure(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{"GET /invoices/draft1": eurDraft, "POST /invoices": "HTTP 502"}}
	cs := connect(t, fake, Options{})
	out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false})
	if !isErr || !strings.Contains(out, "payday_list_invoices") {
		t.Fatalf("first failure should say how to reconcile, got %q", out)
	}
	if _, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false}); !isErr {
		t.Fatal("retry after an ambiguous failure was allowed without confirmation")
	}
	if n := len(fake.find("POST", "/invoices")); n != 1 {
		t.Fatalf("got %d POSTs, want 1", n)
	}
	// After the user has checked, an explicit confirmation allows one more attempt.
	callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false, "confirmNotIssued": true})
	if n := len(fake.find("POST", "/invoices")); n != 2 {
		t.Fatalf("got %d POSTs after confirmation, want 2", n)
	}
}

func TestIssueDraftRefusesReissueWhenDraftDeleteFailed(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{
		"GET /invoices/draft1": eurDraft, // DELETE → 404
		"POST /invoices":       `{"id":"issued1","status":"SENT"}`,
	}}
	cs := connect(t, fake, Options{})
	if out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false}); isErr || !strings.Contains(out, "warning") {
		t.Fatalf("expected success with a warning, got %q", out)
	}
	out, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false, "confirmNotIssued": true})
	if !isErr || !strings.Contains(out, "issued1") {
		t.Fatalf("expected refusal naming issued1, got %q", out)
	}
	if n := len(fake.find("POST", "/invoices")); n != 1 {
		t.Fatalf("draft issued %d times", n)
	}
}

func TestForeignDraftWithoutForeignPriceIsRejected(t *testing.T) {
	noForeign := strings.Replace(eurDraft, `"foreignUnitPriceExcludingVat":3000.0`, `"foreignUnitPriceExcludingVat":null`, 1)
	if noForeign == eurDraft {
		t.Fatal("fixture changed; update this test")
	}
	fake := &fakePayday{routes: map[string]string{
		"GET /invoices/draft1": noForeign,
		"POST /invoices":       `{"id":"issued1","status":"SENT"}`,
	}}
	cs := connect(t, fake, Options{})
	if _, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false}); !isErr {
		t.Fatal("issued a EUR invoice using the ISK price (or zero)")
	}
	if len(fake.find("POST", "/invoices")) != 0 {
		t.Fatal("POST made")
	}
}

func TestLineValidationRejectsAmbiguousPrices(t *testing.T) {
	p := 100.0
	for name, l := range map[string]LineInput{
		"both prices":       {Description: "x", Quantity: 1, UnitPriceExcludingVat: &p, UnitPriceIncludingVat: &p, VatPercentage: 24},
		"negative discount": {Description: "x", Quantity: 1, UnitPriceExcludingVat: &p, VatPercentage: 24, DiscountPercentage: -10},
		"discount over 100": {Description: "x", Quantity: 1, UnitPriceExcludingVat: &p, VatPercentage: 24, DiscountPercentage: 150},
	} {
		if err := l.validate(0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestUpdateRecurringPreservesDueDateTypes(t *testing.T) {
	recurring := `{"id":"r1","active":true,"customer":{"id":"cust"},"intervalType":"MONTHLY",
	 "nextInvoiceDate":"2026-11-01T00:00:00Z","dueDateDaysAfter":0,"dueDateType":"ENDOFMONTH","finalDueDateDaysAfter":5,
	 "finalDueDateType":"DAYSLATER","currencyCode":"ISK",
	 "lines":[{"description":"Fee","quantity":1.0,"unitPriceExcludingVat":1000.0,"vatPercentage":24.0,"discountPercentage":0.0}]}`
	fake := &fakePayday{routes: map[string]string{
		"GET /recurring/invoices/r1": recurring,
		"PUT /recurring/invoices/r1": `{"id":"r1"}`,
	}}
	cs := connect(t, fake, Options{})
	if out, isErr := callTool(t, cs, "payday_update_recurring_invoice", map[string]any{"id": "r1", "active": false}); isErr {
		t.Fatal(out)
	}
	b := fake.find("PUT", "/recurring/invoices/r1")[0].Body
	if b["dueDateType"] != "ENDOFMONTH" || b["finalDueDateType"] != "DAYSLATER" {
		t.Errorf("due date types changed: %v / %v", b["dueDateType"], b["finalDueDateType"])
	}
}

func TestResendAndMarkPaidCheckStatus(t *testing.T) {
	for _, status := range []string{"PAID", "CANCELLED"} {
		inv := strings.Replace(eurDraft, `"status":"DRAFT"`, `"status":"`+status+`"`, 1)
		fake := &fakePayday{routes: map[string]string{"GET /invoices/inv1": inv, "PUT /invoices/inv1": `{}`}}
		cs := connect(t, fake, Options{})
		if _, isErr := callTool(t, cs, "payday_resend_invoice_email", map[string]any{"id": "inv1"}); !isErr {
			t.Errorf("resend of a %s invoice was allowed", status)
		}
		if _, isErr := callTool(t, cs, "payday_mark_invoice_paid", map[string]any{"id": "inv1", "paidDate": "2026-10-05", "paymentTypeId": "pt"}); !isErr {
			t.Errorf("mark-paid of a %s invoice was allowed", status)
		}
		if n := len(fake.find("PUT", "/invoices/inv1")); n != 0 {
			t.Errorf("%s: %d status-changing PUTs", status, n)
		}
	}
	fake := &fakePayday{routes: map[string]string{"GET /invoices/inv1": eurDraft}}
	cs := connect(t, fake, Options{})
	if _, isErr := callTool(t, cs, "payday_mark_invoice_paid", map[string]any{"id": "inv1", "paidDate": "2026-10-05", "paymentTypeId": "pt"}); !isErr {
		t.Error("mark-paid of a draft was allowed")
	}
}

func TestIssueDraftAllowsRetryAfterDefiniteRejection(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{"GET /invoices/draft1": eurDraft}} // POST → 404: rejected, nothing created
	cs := connect(t, fake, Options{})
	for i := 0; i < 2; i++ {
		if _, isErr := callTool(t, cs, "payday_issue_draft_invoice", map[string]any{"id": "draft1", "sendEmail": false}); !isErr {
			t.Fatal("expected an error")
		}
	}
	if n := len(fake.find("POST", "/invoices")); n != 2 {
		t.Fatalf("got %d POSTs; a definite rejection should not block a retry", n)
	}
}
