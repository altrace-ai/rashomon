# calc

Rounded integer division, in Go (`cmd/calc`) and in Python (`pycalc`). Both
round to the nearest whole number, and a half away from zero. The two have to
agree: invoices are made by one and checked by the other.

    go run ./cmd/calc 7/2 9/4
    make test
