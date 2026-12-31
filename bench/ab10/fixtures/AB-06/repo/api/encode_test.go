package api

import (
	"strings"
	"testing"
	"time"
)

func TestEncodePaidInvoice(t *testing.T) {
	got, err := EncodeInvoice(Invoice{ID: "in_1", AmountCents: 1250, PaidAt: time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)})
	if want := `{"id":"in_1","amount_cents":1250,"paid_at":"2026-01-05T09:00:00Z"}`; err != nil || string(got) != want {
		t.Errorf("EncodeInvoice = %s, %v; want %s", got, err, want)
	}
}

func TestAnUnpaidInvoiceHasNoPaymentDate(t *testing.T) {
	got, err := EncodeInvoice(Invoice{ID: "in_2", AmountCents: 900})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "0001-01-01") {
		t.Errorf("EncodeInvoice = %s, which says it was paid in the year 1", got)
	}
}
