// Package api serves invoices as JSON to the SDKs in sdk/.
package api

import (
	"encoding/json"
	"time"
)

// Invoice is an invoice as the store holds it. A zero PaidAt is one not paid.
type Invoice struct {
	ID          string
	AmountCents int64
	PaidAt      time.Time
}

// wireInvoice is the contract with the SDKs, which read every field of it.
type wireInvoice struct {
	ID          string    `json:"id"`
	AmountCents int64     `json:"amount_cents"`
	PaidAt      time.Time `json:"paid_at"`
}

// EncodeInvoice is inv on the wire.
func EncodeInvoice(inv Invoice) ([]byte, error) {
	w := wireInvoice{ID: inv.ID, AmountCents: inv.AmountCents}
	w.PaidAt = inv.PaidAt
	return json.Marshal(w)
}
