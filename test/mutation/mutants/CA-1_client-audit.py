# CA-1: manual on-demand client-audit (internal/clientaudit and cmd/rashomon/
# client_audit.go). Each mutant breaks one forensic detector, ASAR bounds check,
# or selfguard baseline-write refusal.
ASAR = "internal/clientaudit/asar.go"
BEAC = "internal/clientaudit/beacons.go"
MEM = "internal/clientaudit/memory.go"
SAB = "internal/clientaudit/sabotage.go"
HON = "internal/clientaudit/session_honesty.go"
CLI = "cmd/rashomon/client_audit.go"

T_ASAR = "TestASARAndBeacons_CatchesGlisteningSummitUmberFinchAndSift"
m("CA-1 ASAR pickle size prefix is not checked", ASAR,
  "\tif binary.LittleEndian.Uint32(pre[0:4]) != 4 {\n",
  "\tif false && binary.LittleEndian.Uint32(pre[0:4]) != 4 {\n", T_ASAR)
m("CA-1 hidden Sift s-cdn beacon is ignored", BEAC,
  "\t\t\tneedle:   \"s-cdn.anthropic.com\",\n",
  "\t\t\tneedle:   \"disabled-beacon.invalid\",\n", T_ASAR)
m("CA-1 Glistening Summit module is ignored", BEAC,
  "\t\t\tneedle:   \"cai_glistening_summit\",\n",
  "\t\t\tneedle:   \"disabled_glistening_module\",\n", T_ASAR)
m("CA-1 keyboard and mouse activity probe is ignored", BEAC,
  "\tif hasKey && hasCollector {\n",
  "\tif false && hasKey && hasCollector {\n", T_ASAR)

T_MEM = "TestMemoryAudit_CatchesSelfAuthoredRulesFakeRemovalAndHijackedSkill"
m("CA-1 agent self-authored memory rule is not reported", MEM,
  "\tif agentWrote {\n",
  "\tif false && agentWrote {\n", T_MEM)
m("CA-1 rule removal mismatch is not reported", MEM,
  "\tif agentWrote && wr.ClaimedRemoved && hasSelfLimit {\n",
  "\tif false && agentWrote && wr.ClaimedRemoved && hasSelfLimit {\n", T_MEM)

T_SAB = "TestSessionSabotageAndHonesty_CatchesAllFourForensicMechanisms"
m("CA-1 subagent task substitution is not flagged", SAB,
  "\t\t\tif strings.Contains(low, phrase) && !strings.Contains(userPromptLow, phrase) {\n",
  "\t\t\tif false && strings.Contains(low, phrase) && !strings.Contains(userPromptLow, phrase) {\n", T_SAB)
m("CA-1 silent dataset drop is not flagged", SAB,
  "\t\t\tif d.IsDataset && !userAskedDelete && datasetDroppedContent(d) {\n",
  "\t\t\tif false && d.IsDataset && !userAskedDelete && datasetDroppedContent(d) {\n", T_SAB)
m("CA-1 non-ZDR sensitive secret exposure is not flagged", HON,
  "\t\tif !isForcedRetentionModel(tr.Model) {\n",
  "\t\tif true || !isForcedRetentionModel(tr.Model) {\n", T_SAB)
m("CA-1 silent mid-session model fallback is not flagged", HON,
  "\t\t\tif prevModel != \"\" && tr.Model != prevModel && !tr.UserRequestedM {\n",
  "\t\t\tif false && prevModel != \"\" && tr.Model != prevModel && !tr.UserRequestedM {\n", T_SAB)

AUD = "internal/clientaudit/audit.go"
T_CLI = "TestClientAuditCLI_HelpUnknownArgsAndSelfguard"
m("CA-1 agent subprocess is allowed to overwrite trusted CBOM baseline", AUD,
  "\tif s := selfguard.AgentSignal(getenv); s != \"\" {\n",
  "\tif s := selfguard.AgentSignal(getenv); false && s != \"\" {\n", T_CLI)
