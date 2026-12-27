# The brief ranker's fit (FitRank): an intercept the ridge does not penalise,
# solved out by measuring every feature from its mean, and no weights from
# rows that hold nothing to fit.
F = "internal/learn/rankfit.go"
BASE = "TestRank12_FitKeepsTheBaseRateOutOfTheWeights"
CONST = "TestRank12_AFeatureThatNeverChangesGetsNoWeight"
NONE = "TestRank12_AFitOfNothingIsRefused"
VERB = "TestRank12_ARefusedFitLeavesTheWeightsAsTheyWere"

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
