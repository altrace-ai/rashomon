# The brief ranker's fit (FitRank): an intercept the ridge does not penalise,
# solved out by measuring every feature from its mean and then kept, and no
# weights from rows that hold nothing to fit. rank.json holds the intercept
# from version 2 on, and the prompt brief adds it before a role's weight.
F = "internal/learn/rankfit.go"
R = "internal/learn/rank.go"
K = "internal/learn/rankfile.go"
G = "internal/graph/engine/rank.go"
C = "cmd/rashomon/learn_brief.go"
BASE = "TestRank12_FitKeepsTheBaseRateOutOfTheWeights"
SIX = "TestRank12_TheFitIsTheSixUnknownOne"
CONST = "TestRank12_AFeatureThatNeverChangesGetsNoWeight"
NONE = "TestRank12_AFitOfNothingIsRefused"
READ = "TestRank12_AWeightsFileOfEitherVersionReads"
REPO = "TestRank12_WeightsRoundTripThroughTheRepositoryAndMissingMeansDefault"
SCORE = "TestRank12_ScoreIsTheDotProductOfWeightsAndFeatures"
VERB = "TestRank12_ARefusedFitLeavesTheWeightsAsTheyWere"
ROLE = "TestRank_TheInterceptIsWeighedByTheRole"
LIVE = "TestBRRANK1_ABriefRanksByTheRepositorysWeights"

m("RANK-12 the fit has no intercept", F,
  "\t\t\tf[i] = f[i] - first[i] - mean[i]\n", "\t\t\tf[i] = f[i] + 0*(first[i]+mean[i])\n", BASE)
m("RANK-12 features are measured from the first row, not the mean", F,
  "\t\t\tf[i] = f[i] - first[i] - mean[i]\n", "\t\t\tf[i] = f[i] - first[i] - 0*mean[i]\n", BASE)
m("RANK-12 the mean is not divided by the rows", F,
  "\t\tmean[i] /= float64(len(rows))\n", "\t\tmean[i] /= 1\n", BASE)
m("RANK-12 a constant feature's mean is rounded", F,
  "\t\t\td := f[i] - first[i]\n\t\t\tmean[i] += d\n",
  "\t\t\td := f[i] - first[i]\n\t\t\tmean[i] += f[i] - first[i] + 1e-9\n", CONST)
m("RANK-12 rows of one label are fitted", F,
  "return r.Label != rows[0].Label }) {\n", "return r.Label != rows[0].Label }) && false {\n", NONE)
m("RANK-12 rows of one label are fitted by the verb", F,
  "return r.Label != rows[0].Label }) {\n", "return r.Label != rows[0].Label }) && false {\n", VERB)
m("RANK-12 the refusal names the other label", F,
  "rows[0].Label)\n\t}\n\tmean", "1-rows[0].Label)\n\t}\n\tmean", NONE)
m("RANK-12 rows alike in every feature are fitted", F,
  "\tif !varies {\n", "\tif false && !varies {\n", NONE)
m("RANK-12 features that do not go with the label are fitted", F,
  "return math.Abs(x) >= rankNoWeight }) {\n", "return math.Abs(x) >= rankNoWeight }) && false {\n", NONE)

# The intercept: its value, its file, and where it is added.
m("RANK-12 the intercept is the mean label alone", F,
  "\t\tw.B -= w.W[i] * (first[i] + mean[i])\n", "\t\tw.B -= 0 * w.W[i] * (first[i] + mean[i])\n", SIX)
m("RANK-12 the intercept is taken at the first row", F,
  "\t\tw.B -= w.W[i] * (first[i] + mean[i])\n", "\t\tw.B -= w.W[i] * (first[i] + 0*mean[i])\n", SIX)
m("RANK-12 the score leaves the intercept out", R,
  "\ts := w.B\n", "\ts := 0 * w.B\n", SCORE)
m("RANK-12 the file is written without the intercept", K,
  "W: w.W[:], B: w.B}", "W: w.W[:]}", REPO)
m("RANK-12 a version 2 file with no intercept is read", R,
  "f.V == rankVersion && f.B != nil)", "f.V == rankVersion)", READ)
m("RANK-12 a version 1 file is refused", R,
  "(f.V == 1 && f.B == nil || ", "(f.V == 0 && f.B == nil || ", READ)
m("RANK-12 an intercept out of range is read", R,
  "\tif outOfRange(w.B) {\n", "\tif false && outOfRange(w.B) {\n", READ)
m("RANK-12 the brief leaves the intercept out", G,
  "\t\ts := weights.B\n", "\t\ts := 0 * weights.B\n", ROLE)
m("RANK-12 the live brief is not given the intercept", C,
  "W: kept.W, B: kept.B}", "W: kept.W}", LIVE)
