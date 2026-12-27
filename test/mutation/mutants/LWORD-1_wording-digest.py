# LWORD-1: who wrote a lesson's words is shown, and a response is applied only to
# the request it answered (internal/learn/wording.go). One break per output a
# person or the answering agent reads, and per thing the digest covers.
W = "internal/learn/wording.go"
C = "cmd/rashomon/learn.go"
V = "cmd/rashomon/verbs_lessons.go"
I = "internal/learn/ledger.go"

# The digest.
m("LWORD-1 any digest is taken", W,
  "if !hmac.Equal([]byte(in.Digest), []byte(req.Digest)) {", "if req.Digest == \"\" {",
  "TestIngest_RefusesAnAnswerWithNoDigest")
m("LWORD-1 the digest leaves out the lesson id", W,
  "[]any{requestSchema, ls.ID, ls.Text,", "[]any{requestSchema, ls.Text,",
  "TestIngest_RefusesTheDigestOfAnotherLesson")
m("LWORD-1 the digest leaves out the text", W,
  "ls.ID, ls.Text, req.Template, req.Episodes})", "ls.ID, req.Template, req.Episodes})",
  "TestIngest_RefusesAnAnswerOlderThanARewording")
m("LWORD-1 the digest leaves out the episodes", W,
  "req.Template, req.Episodes})", "req.Template})",
  "TestIngest_RefusesAnAnswerOlderThanTheEpisodes")
m("LWORD-1 the digest covers how many episodes are kept", W,
  "req.Template, req.Episodes})", "req.Template, req.Episodes, req.EpisodeKept})",
  "TestIngest_TakesAnAnswerThoughOneMoreEpisodeIsKept")
m("LWORD-1 the digest reads as a secret", W,
  "hex.EncodeToString(m.Sum(nil))[:digestLen]", "hex.EncodeToString(m.Sum(nil))[:4*digestLen]",
  "TestIngest_TakesAnAnswerToTheCurrentRequestAndRemovesIt")
m("LWORD-1 the digest is not keyed", W,
  "\tm := hmac.New(sha256.New, key)\n", "\tm := hmac.New(sha256.New, key[:0])\n",
  "TestPropose_TheDigestIsUnderTheLearnersKey")

# A response taken, and one refused.
m("LWORD-1 a taken response is left", W,
  'if os.Remove(filepath.Join(dir, id+".json")) == nil {', "if false {",
  "TestIngest_TakesAnAnswerToTheCurrentRequestAndRemovesIt")
m("LWORD-1 a refused response is removed", W,
  "\t\t} else {\n\t\t\ttaken = append(taken, base)\n\t\t}\n", "\t\t}\n\t\ttaken = append(taken, base)\n",
  "TestIngest_RefusesAnAnswerWithNoDigest")
m("LWORD-1 an answer goes though its save was refused", W,
  "\t\tif err := l.Save(); err != nil {\n\t\t\tres.Applied = nil\n",
  "\t\tif err := l.Save(); err != nil {\n\t\t\tfor _, id := range taken {\n\t\t\t\tos.Remove(filepath.Join(dir, id+\".json\"))\n\t\t\t}\n\t\t\tres.Applied = nil\n",
  "TestIngest_ASaveThatIsRefusedLeavesTheAnswer")
m("LWORD-1 a lesson with no request is sent to ask for one", W,
  "\t\treturn noRequest, nil\n", "\t\treturn staleAnswer, nil\n",
  "TestIngest_SaysWhereThereIsNoRequestToAnswer")

# Who wrote the words.
m("LWORD-1 the prompt does not say", C,
  "ls.ID, ls.Text, modelLine(ls), to, code)", "ls.ID, ls.Text, \"\", to, code)",
  "TestLearnWording_WhoWroteTheWordsIsShown")
m("LWORD-1 the listing does not say", C,
  "\t\tfmt.Fprint(w, modelLine(ls))\n", "", "TestLearnWording_WhoWroteTheWordsIsShown")
m("LWORD-1 lessons does not say", V,
  "\t\t\t\trows.WriteString(modelLine(learn.Lesson{TextSource: ls.TextSource}))\n", "",
  "TestLearnWording_WhoWroteTheWordsIsShown")
m("LWORD-1 lessons --json does not say", V,
  "Text: ls.Text, TextSource: ls.TextSource,", "Text: ls.Text,",
  "TestLearnWording_WhoWroteTheWordsIsShown")
m("LWORD-1 every lesson is a model's", W,
  "func (ls Lesson) ByModel() bool { return ls.TextSource == textSourceModel }",
  "func (ls Lesson) ByModel() bool { return ls.ID != \"\" }",
  "TestLearnWording_WhoWroteTheWordsIsShown")
m("LWORD-1 an import forgets a model wrote it", I,
  "TextSource: textSourceOf(ls), ", "", "TestImport_KeepsThatAModelWroteTheText")
