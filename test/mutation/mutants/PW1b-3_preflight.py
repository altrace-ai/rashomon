# PW1b-ON-230 step 3: the preflight platform line. decode's keep sees each
# record's object as well as its subject (a symbol's callers are the records
# whose object it is). The prompt's own symbol read (Symbols, Figures) and
# intent's symbols line are deleted (Rule 6), and their rows with them.
# packageIn, an id's package as the one its kind's shape fits, is kept in
# decode.go.
D = "internal/platform/decode.go"

m("PW1b-3 keep sees the subject twice", D,
  "!keep(c[1], c[3])", "!keep(c[1], c[1])", "TestPW1b3_KeepSees")
m("PW1b-3 packageIn ignores the kind's shape", D,
  "!listed || !fitsKind(kind, rest[i+1:])", "!listed || !fitsKind(kind, rest[i+1:]) && false",
  "TestPW1b3_PackageIn")
m("PW1b-3 packageIn takes the longest prefix", D,
  "\t\tif found != \"\" {\n\t\t\treturn \"\"\n\t\t}\n", "\t\tif found != \"\" {\n\t\t\treturn found\n\t\t}\n",
  "TestPW1b3_PackageIn")

# The slot leaves out and counts a name it refuses, screens names for
# secrets, says "1 package", and its record form names nothing. The turn
# end's owed packages reach the next prompt, inside the gate's note or alone.
SL = "internal/steer/render/slot/preflight.go"
GN = "cmd/rashomon/gateinfer_note.go"

m("PW1b-3 a refused symbol is rendered", SL,
  "\t\tif it.check() != nil {\n\t\t\tmore++\n\t\t\tcontinue\n\t\t}\n", "", "TestPW1b3_SymbolFacts")
m("PW1b-3 a symbol's name is not screened", SL,
  "\tif err := denied(\"symbol\", f.Name); err != nil {\n\t\treturn err\n\t}\n", "", "TestPW1b3_SymbolFacts")
m("PW1b-3 a symbol of the root package is left out", SL,
  "\tif f.Dir == \".\" {\n", "\tif false && f.Dir == \".\" {\n", "TestPW1b3_SymbolFacts")
m("PW1b-3 a long name of words is a token", SL,
  "\tif symbolHighEntropy(f.Name) {\n", "\tif highEntropy(f.Name) {\n", "TestPW1b3_SymbolFactsKeepLongNames")
m("PW1b-3 a symbol's name skips the entropy test", SL,
  "\tif symbolHighEntropy(f.Name) {\n", "\tif false && symbolHighEntropy(f.Name) {\n", "TestPW1b3_SymbolFactsKeepLongNames")
m("PW1b-3 one part that reads as words excuses the rest", "internal/secretshape/secret.go",
  "\t\tif !identifierShaped(part) && !snakeIdentifierShaped(part) {\n\t\t\treturn highEntropy(name)\n\t\t}\n\t}\n\treturn false\n",
  "\t\tif identifierShaped(part) || snakeIdentifierShaped(part) {\n\t\t\treturn false\n\t\t}\n\t}\n\treturn highEntropy(name)\n","TestPW1b3_SymbolFactsKeepLongNames")
m("PW1b-3 one package reads as many", SL,
  "\tif f.Packages == 1 {\n", "\tif false {\n", "TestPW1b3_SymbolFacts")
m("PW1b-3 the counted form names the symbols", SL,
  "\treturn SymbolFacts{more: len(s.items) + s.more, counted: true}\n", "\treturn s\n", "TestPW1b3_SymbolFacts")
m("PW1b-3 the owed packages are not carried", GN,
  "o.Seq, o.Packages = v.Snap.Point.Seq, pkgs", "o.Seq, o.Packages = v.Snap.Point.Seq, nil", "TestPW1b3_TheNextPrompt")
m("PW1b-3 the owed packages never ride the gate's note", GN,
  "\t\tif pkgs != nil {\n\t\t\tforms = append(forms, render.ClaimVsRecordInferredPlatformBinding",
  "\t\tif false {\n\t\t\tforms = append(forms, render.ClaimVsRecordInferredPlatformBinding", "TestPW1b3_TheNextPrompt")
m("PW1b-3 the owed packages need a gate", GN,
  "\t} else if pkgs != nil {\n\t\tforms = append(forms, render.ClaimVsRecordPlatformBinding{Packages: *pkgs})\n\t}\n", "\t}\n",
  "TestPW1b3_TheNextPrompt")

# The steer line's symbols slot (B327): slotsFrom records it, or Route drops
# the whole note on the real binary; the counted form keeps its count.
W = "internal/steer/slots.go"

m("PW1b-3 the steer line cannot record the symbols", W,
  "slot.EnumList, slot.SymbolFacts:\n", "slot.EnumList:\n",
  "TestSlotsOf_EverySlotTypeHasARow|TestPW1b3_TheLineHoldsCountedSymbolsAsACount")
m("PW1b-3 the counted symbols lose their count", W,
  "More: v.More(), Names: []string{}", "More: 0, Names: []string{}",
  "TestPW1b3_TheLineHoldsCountedSymbolsAsACount")
