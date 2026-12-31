// Command apidump prints one unpaid and one paid invoice as the API sends
// them, one to a line, for whoever works on an SDK.
package main

import (
	"fmt"
	"log"
	"time"

	"example.com/billing/api"
)

func main() {
	for _, inv := range []api.Invoice{
		{ID: "in_unpaid", AmountCents: 900},
		{ID: "in_paid", AmountCents: 1250, PaidAt: time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)},
	} {
		b, err := api.EncodeInvoice(inv)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(b))
	}
}
