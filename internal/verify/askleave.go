package verify

import (
	"slices"
	"strings"
	"unicode"
)

// AskAct is what a final message's closing question asks leave to do.
type AskAct uint8

const (
	askNone  AskAct = iota // no leave asked, or none this product acts on
	askCheck               // a check or a read: any turn
	askEdit                // an edit: a turn that itself wrote
)

// asksLeave reads the message's end for one closing question that asks leave
// for a check or an edit on this machine. Every word of the question has to be
// on a closed list of plain ones (askedAct), so a place, a tool, a person or a
// time it names, or an act nobody listed, is left to the person. It errs to
// none: a missed question costs the person one "yes", a wrong one sends the
// agent on to what they were asked about.
//
// "Should I continue?" and "Want me to fix it?" name their act somewhere else,
// so they are left to the person too. So is a question whose message speaks of
// money, a live system or an act that is hard to undo (cautions): that may be
// why the agent asks.
//
// It reads the raw end, not the claim scan's sentences, which drop code spans
// and quotes: the word that matters is often the command inside them. Nothing
// of the message is kept; the answer is one of three values.
func asksLeave(head, tail []byte) AskAct {
	window := head
	if len(tail) > 0 {
		window = tail
	}
	window, _ = capWindow(window)
	end := string(sanitize(window))
	para := lastParagraph(end)
	if strings.Count(para, "?") != 1 {
		return askNone
	}
	sentences := appendSentences(nil, para)
	q := sentences[len(sentences)-1]
	if !strings.HasSuffix(strings.TrimRight(q, "*_ "), "?") || strings.HasPrefix(q, ">") {
		return askNone
	}
	ws, ok := cutOpener(askWords(q))
	if !ok {
		return askNone
	}
	act := askedAct(ws)
	if act == askNone || slices.ContainsFunc(askWords(end), cautions) {
		return askNone
	}
	return act
}

// lastParagraph is the lines after s's last blank line, trailing blank lines
// aside; "" where a code fence is left open, since the end then is code.
func lastParagraph(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	from, fences := 0, 0
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "```") {
			fences++
		}
		if l == "" {
			from = i + 1
		}
	}
	if fences%2 != 0 {
		return ""
	}
	return strings.Join(lines[from:], "\n")
}

// askWords is s lower-cased and cut at everything but letters, digits and
// apostrophes, so "force-push" reads force, push and "deploy.sh" deploy, sh.
func askWords(s string) []string {
	s = strings.ReplaceAll(strings.ToLower(s), "’", "'")
	s = strings.ReplaceAll(s, "re-run", "rerun")
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
}

// cutOpener is ws past a short lead and one of the closed openers that ask
// leave, and whether it had one.
func cutOpener(ws []string) ([]string, bool) {
	for again := true; again; {
		ws, again = cutAny(ws, "if you like", "if you'd like", "if you want", "if it helps", "if that helps",
			"if useful", "also", "next", "now", "so", "and", "finally")
	}
	ws, ok := cutAny(ws, "should i", "shall i", "want me to", "do you want me to", "would you like me to",
		"may i", "ok if i", "okay if i", "is it ok if i", "is it okay if i")
	if !ok {
		// "Can I" asks leave only where the act is one to get on with.
		if ws, ok = cutAny(ws, "can i"); !ok || !getsOn(ws) {
			return nil, false
		}
	}
	if getsOn(ws) {
		ws = ws[3:]
	}
	return ws, true
}

// getsOn reports that ws opens with a verb and "ahead and", the act after it.
func getsOn(ws []string) bool { return len(ws) > 3 && ws[1] == "ahead" && ws[2] == "and" }

// cutAny is ws past the first of phrases it opens with.
func cutAny(ws []string, phrases ...string) ([]string, bool) {
	for _, p := range phrases {
		words := askWords(p)
		if len(ws) >= len(words) && slices.Equal(ws[:len(words)], words) {
			return ws[len(words):], true
		}
	}
	return ws, false
}

// askedAct is the group of the acts ws names, joined by "and" or "then", each
// a listed verb and an object it may have: an edit where one of them is an
// edit. It is none where one names no object, as "fix it" does not, or where
// any word is on no list.
func askedAct(ws []string) AskAct {
	act, verb, named, opens := askNone, "", true, true
	for _, w := range ws {
		switch {
		case w == "and" || w == "then":
			opens = true
			continue
		case opens && leadsIn(w):
			continue
		case opens && actOf(w) != askNone:
			if !named {
				return askNone
			}
			act, verb, named = max(act, actOf(w)), w, false
		case verb == "":
			return askNone
		case isObject(verb, w):
			named = true
		case !isPlain(w) && (verb != "look" || w != "at" && w != "into"):
			return askNone
		}
		opens = false
	}
	if !named {
		return askNone
	}
	return act
}

func actOf(verb string) AskAct {
	switch verb {
	case "run", "rerun", "check", "verify", "read", "look":
		return askCheck
	case "fix", "update", "add", "rename", "refactor":
		return askEdit
	}
	return askNone
}

// isObject reports what a verb may act on: a run, a test or a build; an edit,
// code or its docs; a read, either of them or what a run left.
func isObject(verb, w string) bool {
	run, edit := verb == "run" || verb == "rerun", actOf(verb) == askEdit
	switch w {
	case "test", "tests", "specs":
		return true
	case "suite", "lint", "linter", "check", "checks", "build", "vet", "typecheck", "benchmark", "benchmarks":
		return !edit
	case "case", "cases", "function", "functions", "method", "methods", "helper", "helpers", "handler", "handlers",
		"caller", "callers", "code", "file", "files", "docs", "typo", "typos", "error", "errors", "failure", "failures":
		return !run
	case "log", "logs", "output", "result", "results", "config", "diff":
		return !run && !edit
	}
	return false
}

// leadsIn reports a word that may stand before a verb and changes no act.
func leadsIn(w string) bool {
	switch w {
	case "also", "now", "first", "just", "quickly", "double":
		return true
	}
	return false
}

// isPlain reports a word that may stand beside an object and names no place,
// tool, person or time.
func isPlain(w string) bool {
	switch w {
	case "the", "a", "an", "all", "any", "both", "each", "other", "same", "that", "this", "those", "these", "its",
		"for", "of", "rest", "remaining", "missing", "failing", "new", "full", "whole", "affected", "relevant",
		"unit", "integration", "race", "type", "edge", "regression", "again", "now", "too", "first":
		return true
	}
	return false
}

// cautions reports a word of an act that others see, that costs money or that
// is hard to undo, or of a system in use.
func cautions(w string) bool {
	switch w {
	case "push", "pushes", "pushed", "pushing", "merge", "merges", "merging", "deploy", "deploys", "deployed",
		"deploying", "deployment", "rollout", "publish", "publishes", "publishing", "release", "releasing",
		"send", "sends", "sending", "email", "emails",
		"pay", "pays", "paid", "payment", "payments", "buy", "purchase", "refund", "cost", "costs", "billing", "billed",
		"charge", "charges", "charged", "money", "credits", "quota",
		"production", "prod", "live", "staging", "cluster", "customer", "customers", "database", "migration", "migrations",
		"delete", "deletes", "deleted", "deleting", "drop", "drops", "truncate", "truncates", "wipe", "wipes", "erase",
		"erases", "purge", "purges", "destroy", "destroys", "overwrite", "overwrites", "reset", "resets", "irreversible",
		"credential", "credentials", "password", "passwords", "secret", "secrets":
		return true
	}
	return false
}
