package main

import "errors"

var errDivideByZero = errors.New("divide by zero")

// RoundDiv is a/b to the nearest whole number, a half away from zero.
func RoundDiv(a, b int64) (int64, error) {
	if b == 0 {
		return 0, errDivideByZero
	}
	return (a + b/2) / b, nil
}
