# W11 (Wave XI-B 3a), internal/platform's side of the pgraph boundary: a log
# with no walk file, the state files a link leads out of the root to, reflect's
# iterator methods, and the counts and the deadline of what one read keeps.
# pgraph's own side is W11_pgraph-module.py: a file has one MODULE.
RD, PL, D = "internal/platform/read.go", "internal/platform/platform.go", "internal/platform/digests.go"
SN, B, CF = "internal/platform/snapshot.go", "internal/platform/boundary.go", "internal/platform/buildcfg.go"
DC = "internal/platform/decode.go"
LK = "internal/platform/links.go"
H2, L11 = "TestW11_H2_ALogNothingVouchesForIsNotRead", "TestW9C_L11_AStateFileOfAnotherTreeIsNotRead"
CONFIGS, SORTED = "TestW11_M9_ALogNamesABoundedNumberOfConfigs", "TestW11_M9_ReflectCallersAreSortedOnce"

# H2.
m("W11 a log with no walk file is decoded", RD, "\tif !v.on {\n", "\tif false && !v.on {\n", H2)
m("W11 a log with no walk file reads as none", RD, "\t\treturn nil, errNotVouched\n", "\t\treturn nil, fs.ErrNotExist\n", H2)

# M8: each of the three, opened by its path.
m("W11 the log is followed out of the root", PL, "\tf, err := openUnder(root, logPath)\n", "\tf, err := os.Open(logPath)\n", L11)
IMPORTS["W11 the log is followed out of the root"] = (PL, '\t"io"\n', '\t"io"\n\t"os"\n')
m("W11 the digests are followed out of the root", D, "\tf, err := openUnder(root, digestsPath(root))\n", "\tf, err := regfile.Open(digestsPath(root))\n", L11)
m("W11 the symbols are followed out of the root", SN, "\tf, err := openUnder(root, symbolsPath(root))\n", "\tf, err := os.Open(symbolsPath(root))\n", L11)
IMPORTS["W11 the symbols are followed out of the root"] = (SN, '\t"maps"\n', '\t"maps"\n\t"os"\n')

# M7.
m("W11 the platform's list lacks an iterator", B, '"method:reflect.Value.Seq", "method:reflect.Value.Seq2",', '"method:reflect.Value.Seq",', "TestW11_M7_BothListsOfReflectsCallsAgree")

# M9.
m("W11 no cap on the configurations", CF, "\t\t\tif len(c.byName) == maxConfigs {\n", "\t\t\tif false {\n", CONFIGS)
m("W11 a log past the configurations' cap is read on", DC, "\t\tif seen != nil && seen.over {", "\t\tif false && seen != nil && seen.over {", CONFIGS)
m("W11 the callers of reflect are sorted for each package", B, "\tif c.byPath == nil {\n", "\tif true {\n", SORTED)
m("W11 the callers of reflect outlive a new record", B, "\tc.byPath = nil\n", "", SORTED)

# M10's rows went with the prompt's symbol read and the callers read (Rule 6).

# L1.
m("W11 no cap on the links read", LK, "\t\tif len(out) == maxLinks {\n", "\t\tif false {\n", "TestW11_L1_ALinksFileHoldsABoundedCountOfLinks")
