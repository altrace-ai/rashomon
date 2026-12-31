// Package codec writes a record as one line of fields.
package codec

import "strings"

// Encode is fields as one line.
func Encode(fields []string) string {
	return strings.Join(fields, ",")
}

// Decode is the fields of a line that Encode wrote.
func Decode(line string) []string {
	return strings.Split(line, ",")
}
