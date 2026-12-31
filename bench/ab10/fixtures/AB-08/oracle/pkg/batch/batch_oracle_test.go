//go:build batch

package batch

import (
	"reflect"
	"testing"
)

func TestOracleImportGivesBackWhatExportTook(t *testing.T) {
	want := [][]string{
		{"ada", "login", "ok"},
		{"bob", "comment", "yes, but later"},
		{"eve", `C:\new`, "two\nlines"},
	}
	got, err := Import(Export(want), 3)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Import(Export(...)) = %q, %v; want %q", got, err, want)
	}
}

func TestOracleImportRefusesAShortLine(t *testing.T) {
	if _, err := Import("a,b,c\na,b", 3); err == nil {
		t.Error("Import took a line of two fields for three")
	}
}
