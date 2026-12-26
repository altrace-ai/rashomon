package editmarks

import glang "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

// GeneratedHead is how much of a file's start GeneratedSource reads.
const GeneratedHead = glang.MaxGeneratedHead

// GeneratedSource is the generator that wrote the file relPath, the source a
// change belongs in and the command that writes the file again, false where no
// generator is known or its source is not established.
//
// It is the other half of Generated: that one says a file is a generator's,
// from its header alone, and is what the record keeps (GeneratedHeader); this
// one says where the edit should have gone, and nothing it returns is stored in
// a mark (store.EditMarks holds the closed ids and no path).
func GeneratedSource(head []byte, root, relPath string, readFile func(string) ([]byte, bool)) (tool, source, regenHint string, ok bool) {
	return glang.GeneratedSource(head, root, relPath, readFile)
}
