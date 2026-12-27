# ASK-HOLD1: a Stop sends the agent back once where the turn ends by asking
# leave for a check, or, after a write, an edit. The word test is
# internal/verify's asksLeave, the switch internal/store's, the guards
# cmd/rashomon's; each row drops one of them.
A = "internal/verify/askleave.go"
V = "internal/verify/stop_continue.go"
C = "cmd/rashomon/stop_continue.go"
S = "internal/store/config.go"
KNOWN = "TestAskLeave_KnownAnswers"
CAUSE = "TestAskLeave_TheCause"
STOP = "TestStopContinue_AQuestionAskingLeave"
SWITCH = "TestStopContinue_TheAskSwitchIsOffUntilAPersonSetsItOn"

# The word test.
m("ASK-HOLD1 two questions in the last paragraph ask", A, 'if strings.Count(para, "?") != 1 {', 'if strings.Count(para, "?") == 0 {', KNOWN)
m("ASK-HOLD1 a word on no list is passed over", A, 'case !isPlain(w) && (verb != "look" || w != "at" && w != "into"):', "case false:", KNOWN)
m("ASK-HOLD1 an act with no object of its own asks", A, "\tif !named {\n\t\treturn askNone\n\t}\n\treturn act\n", "\t_ = named\n\treturn act\n", KNOWN)
m("ASK-HOLD1 a first act with no object asks", A, "\t\t\tif !named {\n\t\t\t\treturn askNone\n\t\t\t}\n", "", KNOWN)
m("ASK-HOLD1 what the message warns of is not read", A, "act == askNone || slices.ContainsFunc(askWords(end), cautions)", "act == askNone || slices.ContainsFunc(askWords(q), cautions)", KNOWN)
m("ASK-HOLD1 run takes any object", A, '\t\treturn !run\n', '\t\treturn true\n', KNOWN)
m("ASK-HOLD1 a second edit leaves the question a check", A, "max(act, actOf(w))", "min(max(act, askCheck), actOf(w))", KNOWN)
m("ASK-HOLD1 can I is always leave", A, 'cutAny(ws, "can i"); !ok || !getsOn(ws) {', 'cutAny(ws, "can i"); !ok {', KNOWN)
m("ASK-HOLD1 an open code fence is read as prose", A, "if fences%2 != 0 {", "if false {", KNOWN)
m("ASK-HOLD1 the head is read over the tail", A, "if len(tail) > 0 {", "if false {", "TestAskLeave_TheTailIsTheMessagesEnd")

# The cause.
m("ASK-HOLD1 a question continues nothing", V, "return ContinueCause{Kind: ContinueAsk}", "return ContinueCause{}", CAUSE)
m("ASK-HOLD1 a check is not asked about", V, "v.Scan.Ask == askCheck || ", "", CAUSE)
m("ASK-HOLD1 an edit is sent off with no write", V, " && v.Turn.Writes > 0 {", " {", CAUSE)

# The switch and the guards.
m("ASK-HOLD1 the switch is on until set", S, "return c.ContinueAsk != nil && *c.ContinueAsk }", "return c.ContinueAsk == nil || *c.ContinueAsk }", SWITCH)
m("ASK-HOLD1 the switch is not read", C, "return c.ContinueAskOn() && ", "return ", STOP)
m("ASK-HOLD1 a question in plan mode continues", C, ' && p.PermissionMode != "plan"', "", STOP)
m("ASK-HOLD1 an unstated permission mode continues", C, 'p.PermissionMode != "" && ', "", STOP)
m("ASK-HOLD1 a turn the payload does not name continues", C, ' && p.StopPromptID != ""', "", "TestStopContinue_AQuestionOfAnUnnamedTurn")
m("ASK-HOLD1 a question takes the other switch", C, "if kind != verify.ContinueAsk {", "if true {", STOP)
m("ASK-HOLD1 the card row gives no stop", "internal/verify/tosteer_card.go", " || id == pattern.AskLeave)", ")", STOP)
m("ASK-HOLD1 a closing question hides the confirmation", C, ' && k != verify.ContinueAsk {', " {", "TestStopContinue_AQuestionDoesNotHideTheConfirmation")
