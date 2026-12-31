// Command calc prints each a/b it is given, rounded, one to a line.
package main

import (
	"fmt"
	"os"
)

func main() {
	for _, arg := range os.Args[1:] {
		var a, b int64
		if _, err := fmt.Sscanf(arg, "%d/%d", &a, &b); err != nil {
			fmt.Fprintf(os.Stderr, "calc: %q is not a/b\n", arg)
			os.Exit(2)
		}
		q, err := RoundDiv(a, b)
		if err != nil {
			fmt.Fprintln(os.Stderr, "calc:", err)
			os.Exit(1)
		}
		fmt.Println(q)
	}
}
