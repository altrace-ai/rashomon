# POLY-1: end-to-end polyglot unit discovery, nested Python containers, JVM/TS/Ruby
# polyglot manifest discovery, and `rashomon graph index --refresh`.
PYP = "internal/graph/lang/pylite/infer_polyglot.go"
PYI = "internal/graph/lang/pylite/infer.go"
TSI = "internal/graph/lang/treesit/infer.go"
TSS = "internal/graph/lang/treesit/spec.go"
GOI = "internal/graph/lang/gopg/infer.go"
REF = "internal/graph/index/refresh.go"
GRF = "cmd/rashomon/graph.go"

m("POLY-1 polyglot root suppresses bare Python subtrees", PYP,
  "\treturn true\n}\n\n// unownedGoRootPackages",
  "\treturn false\n}\n\n// unownedGoRootPackages",
  "TestPolyglot_AllTenCoveredLanguagesEndToEnd")

m("POLY-1 nested common/python container loses module root", PYP,
  "\t\tfor _, sub := range []string{\"python\", \"py\", \"src/main/python\"} {\n",
  "\t\tfor _, sub := range []string{} {\n",
  "TestPolyglot_AllTenCoveredLanguagesEndToEnd")

m("POLY-1 root requirements.txt drops sibling Python subtrees when subproject pyproject.toml exists", PYI,
  "\t\tif near[d] && !hasUnownedPy(d, files, from) {\n",
  "\t\tif near[d] {\n",
  "TestPolyglot_RootRequirementsFallbackWithNestedPyproject")

m("POLY-1 Go root fails to discover real Python package subtrees", PYI,
  "\tif from[\".\"] == \"\" {\n\t\tunits = append(units, unownedGoRootPackages(files, from)...)\n\t}\n",
  "",
  "TestPolyglot_GoRootDiscoversPackagesAndSubprojectsWithoutLooseScripts")

m("POLY-1 Kotlin missing build.sbt manifest in polyglot JVM repo", TSS,
  "{lang: \"kotlin\", name: \"Kotlin\", manifests: []string{\"pom.xml\", \"build.gradle\", \"build.gradle.kts\", \"build.sbt\"}",
  "{lang: \"kotlin\", name: \"Kotlin\", manifests: []string{\"pom.xml\", \"build.gradle\", \"build.gradle.kts\"}",
  "TestPolyglot_AllTenCoveredLanguagesEndToEnd")

m("POLY-1 weak tsconfig splits outer package.json unit", TSI,
  "\tfor d, f := range weak {\n\t\tif _, ok := projectOf(d, marks, sp.outermost); !ok {\n",
  "\tfor d, f := range weak {\n\t\tif true {\n",
  "TestPolyglot_GoRootDiscoversPackagesAndSubprojectsWithoutLooseScripts")

m("POLY-1 non-Go polyglot root suppresses PHP and Ruby bare discovery", TSI,
  "\tcase \"ts\", \"php\", \"ruby\":\n",
  "\tcase \"ts\":\n",
  "TestPolyglot_AllTenCoveredLanguagesEndToEnd")

m("POLY-1 vendored Go module inferred under deps", GOI,
  "c == \"testdata\" || c == \"vendor\" || c == \"deps\" || c == \"thirdparty\"",
  "c == \"testdata\"",
  "TestPolyglot_AllTenCoveredLanguagesEndToEnd")

m("POLY-1 RefreshConfig drops existing service_map", REF,
  "\tsm := maps.Clone(existing.ServiceMap)\n",
  "\tsm := maps.Clone(map[string]string(nil))\n",
  "TestPolyglot_RefreshConfigPreservesServiceMapKnowledgeAndPrunesDeletedUnits")

m("POLY-1 RefreshConfig fails to prune deleted units", REF,
  "\t\tif !unitPathExists(root, u.Path) {\n",
  "\t\tif false && !unitPathExists(root, u.Path) {\n",
  "TestPolyglot_RefreshConfigPreservesServiceMapKnowledgeAndPrunesDeletedUnits")

m("POLY-1 stale config omits --refresh CLI hint", GRF,
  "\tif su.inf == nil && su.ref == nil && (hasOmittedUnits(r.Left) || r.UnconfiguredManifests > 0) {\n",
  "\tif false {\n",
  "TestPolyglot_GraphIndexStaleConfigPrintsRefreshHintAndRefreshHealsEndToEnd")

m("POLY-1 nested Python manifest false-positives as unconfigured after refresh", "internal/graph/index/unclaimed.go",
  "\t\tif dir == \".\" || strings.HasPrefix(p, dir+\"/\") {\n",
  "\t\tif dir == \".\" && p != \"\" {\n",
  "TestPolyglot_RefreshConfigPreservesServiceMapKnowledgeAndPrunesDeletedUnits")

m("POLY-1 incremental build fails to reuse untouched language subgraphs", "internal/graph/index/incremental.go",
  "\t\tif !dirtyLang[l] && len(w.files[i]) > 0 && prevHdr.Producers[l] != \"\" {\n",
  "\t\tif false && !dirtyLang[l] && len(w.files[i]) > 0 && prevHdr.Producers[l] != \"\" {\n",
  "TestPolyglot_GraphUpdateIncrementalLiveOverlayAndArchitectureReportEndToEnd")

m("POLY-1 live working-tree overlay ignores uncommitted modified files", "internal/graph/index/dirty.go",
  "\t\tif dig := graph.ContentDigest(content); dig != tf.digest {\n",
  "\t\tif dig := graph.ContentDigest(content); false && dig != tf.digest {\n",
  "TestPolyglot_GraphUpdateIncrementalLiveOverlayAndArchitectureReportEndToEnd")

m("POLY-1 live working-tree overlay fails to retract deleted files", "internal/graph/index/dirty.go",
  "\t\tif ed.deleted {\n",
  "\t\tif false && ed.deleted {\n",
  "TestPolyglot_GraphUpdateIncrementalLiveOverlayAndArchitectureReportEndToEnd")

m("POLY-1 Tarjan SCC drops circular community dependencies", "internal/graph/archreport/cycles.go",
  "\t\t\tif len(scc) >= 2 {\n",
  "\t\t\tif len(scc) >= 999 {\n",
  "TestPolyglot_ArchReportCommunitiesGodNodesBridgesAndTarjanCycles")

m("POLY-1 Python project-root __init__.py dropped from inferred units", PYI,
  "\tif hasRootInit {\n",
  "\tif false && hasRootInit {\n",
  "TestPolyglot_PythonProjectRootInitSetupAndLargeBridgeModuleZeroFalseOmissions")

m("POLY-1 project build manifest setup.py triggers false omitted-directory warning", "internal/graph/index/unclaimed.go",
  "\tif !mode.IsRegular() || len(o.relevant) == 0 || ignoredOmittedPath(rel) || lang.IsProjectManifestName(path.Base(rel)) {\n",
  "\tif !mode.IsRegular() || len(o.relevant) == 0 || ignoredOmittedPath(rel) {\n",
  "TestPolyglot_PythonProjectRootInitSetupAndLargeBridgeModuleZeroFalseOmissions")

m("POLY-1 JVM-Python BridgeRecords 1MiB file cap triggers false WireCut on 1-4MiB Python modules", "internal/graph/lang/wiregraph_records.go",
  "\tmaxBridgeFile = 4 << 20\n",
  "\tmaxBridgeFile = 1 << 20\n",
  "TestPolyglot_PythonProjectRootInitSetupAndLargeBridgeModuleZeroFalseOmissions")



