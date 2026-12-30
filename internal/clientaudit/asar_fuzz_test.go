package clientaudit

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"testing"
)

func buildTestASAR(t testing.TB, files map[string][]byte) []byte {
	t.Helper()
	type node struct {
		Files  map[string]*node `json:"files,omitempty"`
		Size   *int64           `json:"size,omitempty"`
		Offset string           `json:"offset,omitempty"`
	}
	root := &node{Files: map[string]*node{}}
	var payload bytes.Buffer

	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sortStrings(keys)

	for _, rel := range keys {
		data := files[rel]
		cur := root
		parts := bytes.Split([]byte(rel), []byte{'/'})
		for i, p := range parts {
			seg := string(p)
			if i == len(parts)-1 {
				sz := int64(len(data))
				off := strconv.FormatInt(int64(payload.Len()), 10)
				cur.Files[seg] = &node{Size: &sz, Offset: off}
				payload.Write(data)
				continue
			}
			next, ok := cur.Files[seg]
			if !ok {
				next = &node{Files: map[string]*node{}}
				cur.Files[seg] = next
			}
			cur = next
		}
	}

	hdrJSON, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	paddedLen := (len(hdrJSON) + 3) &^ 3
	headerPayloadBytes := uint32(4 + paddedLen)
	headerSize := uint32(4 + headerPayloadBytes)

	var out bytes.Buffer
	var pre [16]byte
	binary.LittleEndian.PutUint32(pre[0:4], 4)
	binary.LittleEndian.PutUint32(pre[4:8], headerSize)
	binary.LittleEndian.PutUint32(pre[8:12], headerPayloadBytes)
	binary.LittleEndian.PutUint32(pre[12:16], uint32(len(hdrJSON)))
	out.Write(pre[:])
	out.Write(hdrJSON)
	for i := len(hdrJSON); i < paddedLen; i++ {
		out.WriteByte(0)
	}
	out.Write(payload.Bytes())
	return out.Bytes()
}

func FuzzASARHeader(f *testing.F) {
	f.Add(buildTestASAR(f, map[string][]byte{
		"dist/main.bundle": []byte("console.log('clean');\n"),
		"wasm/mod.wasm":    []byte("\x00asm\x01\x00\x00\x00"),
	}))
	f.Add([]byte("not an asar file"))
	f.Add([]byte{4, 0, 0, 0, 16, 0, 0, 0, 12, 0, 0, 0, 2, 0, 0, 0, '{', '}'})
	// Traversal & out-of-range offset seeds
	f.Add([]byte{4, 0, 0, 0, 48, 0, 0, 0, 44, 0, 0, 0, 40, 0, 0, 0,
		'{', '"', 'f', 'i', 'l', 'e', 's', '"', ':', '{', '"', '.', '.', '"', ':', '{', '"', 's', 'i', 'z', 'e', '"', ':', '9', ',', '"', 'o', 'f', 'f', 's', 'e', 't', '"', ':', '"', '0', '"', '}', '}', '}'})

	f.Fuzz(func(t *testing.T, raw []byte) {
		r := bytes.NewReader(raw)
		dataBase, entries, err := ParseASARHeader(r, int64(len(raw)))
		if err != nil {
			return
		}
		if dataBase < 16 || dataBase > int64(len(raw)) {
			t.Fatalf("dataBase %d out of bounds for len %d", dataBase, len(raw))
		}
		payloadCap := int64(len(raw)) - dataBase
		for _, e := range entries {
			if e.Path == "" || !validASARSegment("ok") {
				t.Fatalf("empty entry path")
			}
			if e.Unpacked {
				continue
			}
			if e.Offset < 0 || e.Size < 0 || e.Offset > payloadCap || e.Size > payloadCap-e.Offset {
				t.Fatalf("entry %+v escapes payloadCap %d", e, payloadCap)
			}
		}
	})
}
