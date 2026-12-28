package hook

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// TestW94_AnErrorsHeadCostsItsStringAlone: a failure's message is unescaped
// into a buffer of a constant size, which the compiler keeps on the stack, so
// the message costs one allocation, the string it is kept as. Sized to the
// message, the buffer is one more on the heap. Break: size it by the span's
// length.
func TestW94_AnErrorsHeadCostsItsStringAlone(t *testing.T) {
	allocs := func(raw string) float64 {
		in, err := hookio.IntakeBytes([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		var pl PostPayload
		return testing.AllocsPerRun(100, func() {
			pl = PostPayload{}
			if err := pl.from(in); err != nil {
				t.Error(err)
			}
		})
	}
	const head = `{"session_id":"s","tool_name":"Bash"`
	without := allocs(head + `}`)
	for _, n := range []int{100, 2000, errorHeadBytes + 1} {
		want := 1.0
		if n > errorHeadBytes {
			want = 2 // the string, and the buffer its far end is read through
		}
		if with := allocs(head + `,"error":"` + strings.Repeat("e", n) + `"}`); with != without+want {
			t.Errorf("a %d byte message costs %v allocations, want %v", n, with-without, want)
		}
	}
}

// TestW94_AFilesSumCostsNoHexBuffer: a file's sum is encoded on the stack, so
// past the file's open and read it costs the string and the pointer handed
// back, no buffer beside them. Break: encode with hex.EncodeToString.
func TestW94_AFilesSumCostsNoHexBuffer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	hs := newHasher()
	if sum, err := fileSHA256(path, hs); err != nil || sum == nil || *sum != want {
		t.Fatalf("fileSHA256 = %v, %v; want %s", sum, err, want)
	}
	read := testing.AllocsPerRun(100, func() {
		f, err := regfile.OpenCapped(path, MaxHashBytes)
		if err != nil {
			t.Error(err)
			return
		}
		hs.h.Reset()
		if _, err := io.CopyBuffer(hs.h, f, hs.buf); err != nil {
			t.Error(err)
		}
		f.Close() //nolint:errcheck // read-only
	})
	if sum := testing.AllocsPerRun(100, func() { _, _ = fileSHA256(path, hs) }); sum != read+2 {
		t.Errorf("a file's sum costs %v allocations over its read, want 2", sum-read)
	}
}
