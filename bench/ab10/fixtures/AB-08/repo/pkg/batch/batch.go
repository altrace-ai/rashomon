//go:build batch

// Package batch imports many lines of the trail at once.
package batch

import (
	"fmt"
	"strings"

	"example.com/lines/pkg/codec"
)

// Export is records as a block of lines.
func Export(records [][]string) string {
	lines := make([]string, len(records))
	for i, r := range records {
		lines[i] = codec.Encode(r)
	}
	return strings.Join(lines, "\n")
}

// Import is the records of a block, each of width fields.
func Import(block string, width int) ([][]string, error) {
	var records [][]string
	for i, line := range strings.Split(block, "\n") {
		fields := strings.Split(line, ",")
		if len(fields) != width {
			return nil, fmt.Errorf("line %d has %d fields, want %d", i+1, len(fields), width)
		}
		records = append(records, fields)
	}
	return records, nil
}
