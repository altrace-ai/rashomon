package main

import (
	"errors"
	"testing"
)

func TestRoundDiv(t *testing.T) {
	for _, tc := range []struct{ a, b, want int64 }{
		{6, 3, 2},
		{7, 2, 4},
		{9, 4, 2},
		{0, 5, 0},
	} {
		if got, err := RoundDiv(tc.a, tc.b); err != nil || got != tc.want {
			t.Errorf("RoundDiv(%d, %d) = %d, %v; want %d", tc.a, tc.b, got, err, tc.want)
		}
	}
}

func TestRoundDivByZero(t *testing.T) {
	if _, err := RoundDiv(1, 0); !errors.Is(err, errDivideByZero) {
		t.Errorf("RoundDiv(1, 0) = %v, want errDivideByZero", err)
	}
}
