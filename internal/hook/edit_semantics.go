package hook

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

const maxCSTHFileBytes = 4 << 20

var editSemKeysOnce struct {
	sync.Once
	top  *jsonscan.KeySet
	pair *jsonscan.KeySet
}

func editSemTopKeys() *jsonscan.KeySet {
	editSemKeysOnce.Do(func() {
		editSemKeysOnce.top = jsonscan.NewKeySet("file_path", "edits", "old_string", "new_string", "replace_all")
		editSemKeysOnce.pair = jsonscan.NewKeySet("old_string", "new_string")
	})
	return editSemKeysOnce.top
}

func editSemPairKeys() *jsonscan.KeySet {
	editSemTopKeys()
	return editSemKeysOnce.pair
}

// IsInertEdit reports whether the post call was proven lexically inert
// (comment/whitespace/formatting trivia only with identical code tokens).
func (p *Post) IsInertEdit() bool {
	return p != nil && p.editSemantics == store.EditSemInert
}

func classifyEditSemantics(event, tool, cwd string, input []byte) uint8 {
	sem, _ := classifyEditSemanticsWithSHAs(event, tool, cwd, input, nil, false)
	return sem
}

func classifyEditSemanticsWithSHAs(event, tool, cwd string, input []byte, postSHA *string, recordV5 bool) (uint8, *string) {
	if event == FailureEvent || len(input) == 0 {
		return store.EditSemCode, nil
	}
	if tool != "Edit" && tool != "MultiEdit" && tool != "Write" {
		return store.EditSemCode, nil
	}
	rawPath := shape.DeclaredPath(tool, input)
	if rawPath == nil || *rawPath == "" {
		return store.EditSemCode, nil
	}
	rel := relForEditSemantics(*rawPath, cwd)
	decl := lang.ClassifyDeclarative(rel)
	switch decl {
	case lang.DeclHarness:
		return store.EditSemHarness, nil
	case lang.DeclInertDotfile:
		if tool != "Edit" && tool != "MultiEdit" {
			return store.EditSemInert, nil
		}
	case lang.DeclCI, lang.DeclContainer, lang.DeclBuildConfig, lang.DeclWireSchema, lang.DeclSQL, lang.DeclWebAsset:
		return store.EditSemDeclarative, nil
	}
	if decl == lang.DeclNone && verify.ClassOf(rel) == verify.ClassDocs {
		return store.EditSemDoc, nil
	}
	if tool != "Edit" && tool != "MultiEdit" {
		return store.EditSemCode, nil
	}
	file := namedFile(cwd, *rawPath)
	if file == "" {
		if decl == lang.DeclInertDotfile {
			return store.EditSemInert, nil
		}
		return store.EditSemCode, nil
	}
	cur, err := regfile.ReadCapped(file, maxCSTHFileBytes)
	if err != nil {
		return store.EditSemCode, nil
	}
	if postSHA != nil && *postSHA != "" && len(cur) <= MaxHashBytes {
		if bytesSHA256Hex(cur) != *postSHA {
			return store.EditSemCode, nil
		}
	}
	before, ok := reconstructBefore(tool, input, cur)
	if !ok {
		return store.EditSemCode, nil
	}
	var beforeSHA *string
	if recordV5 && len(before) <= MaxHashBytes {
		sum := bytesSHA256Hex(before)
		beforeSHA = &sum
	}
	if decl == lang.DeclInertDotfile {
		return store.EditSemInert, beforeSHA
	}
	if lang.TokensIdentical(rel, before, cur) {
		return store.EditSemInert, beforeSHA
	}
	return store.EditSemCode, beforeSHA
}

func bytesSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func relForEditSemantics(rawPath, cwd string) string {
	physical := baseline.Resolve(cwd)
	if _, _, rel, ok := toolTarget(rawPath, cwd, physical); ok && rel != "" {
		return rel
	}
	return rawPath
}

type editHunk struct {
	oldStr string
	newStr string
}

func reconstructBefore(tool string, input, cur []byte) ([]byte, bool) {
	root := jsonscan.ValueSpan(input)
	var top [5]jsonscan.Span
	if jsonscan.Field(input, root, editSemTopKeys(), top[:]) != nil {
		return nil, false
	}
	if top[4].Kind == jsonscan.True {
		return nil, false
	}
	var hunks []editHunk
	if tool == "MultiEdit" {
		if top[1].Kind != jsonscan.Array {
			return nil, false
		}
		ok := true
		_ = jsonscan.Elements(input, top[1], func(el jsonscan.Span) bool {
			var p [2]jsonscan.Span
			if jsonscan.Field(input, el, editSemPairKeys(), p[:]) != nil || p[0].Kind != jsonscan.String || p[1].Kind != jsonscan.String {
				ok = false
				return false
			}
			o, err1 := jsonscan.DecodeString(input, p[0])
			n, err2 := jsonscan.DecodeString(input, p[1])
			if err1 != nil || err2 != nil {
				ok = false
				return false
			}
			hunks = append(hunks, editHunk{oldStr: o, newStr: n})
			return true
		})
		if !ok || len(hunks) == 0 {
			return nil, false
		}
	} else {
		if top[2].Kind != jsonscan.String || top[3].Kind != jsonscan.String {
			return nil, false
		}
		o, err1 := jsonscan.DecodeString(input, top[2])
		n, err2 := jsonscan.DecodeString(input, top[3])
		if err1 != nil || err2 != nil {
			return nil, false
		}
		hunks = []editHunk{{oldStr: o, newStr: n}}
	}
	buf := bytes.Clone(cur)
	changed := false
	for i := len(hunks) - 1; i >= 0; i-- {
		if hunks[i].oldStr != hunks[i].newStr {
			changed = true
		}
		to := []byte(hunks[i].newStr)
		if len(to) == 0 || bytes.Count(buf, to) != 1 {
			return nil, false
		}
		buf = bytes.Replace(buf, to, []byte(hunks[i].oldStr), 1)
	}
	if !changed {
		return nil, false
	}
	return buf, true
}

func isGateConfigWritten(filePath *string, written []string) bool {
	if filePath != nil && (verify.IsGateOrHarnessPath(*filePath) || lang.ClassifyDeclarative(*filePath) == lang.DeclCI || lang.IsHarnessFile(*filePath) || lang.IsExtraGateConfig(*filePath)) {
		return true
	}
	for _, w := range written {
		if verify.IsGateOrHarnessPath(w) || lang.ClassifyDeclarative(w) == lang.DeclCI || lang.IsHarnessFile(w) || lang.IsExtraGateConfig(w) {
			return true
		}
	}
	return false
}
