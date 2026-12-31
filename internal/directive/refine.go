package directive

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

const maxRefineTranscriptBytes = 64 << 20

// ImpliedSubcommands maps a projected session-directive rule ID to the explicit
// subcommands the person forbade for that program (for example, "Do not run git
// commit" -> ["commit"]), read in memory from transcriptPath and stored nowhere
// (D160, C5). A directive that forbade the whole program ("never run git") has
// no entry in the returned map and continues to forbid every invocation of it.
func ImpliedSubcommands(ds []session.DirectiveRef, transcriptPath string, installKey []byte) map[string][]string {
	if transcriptPath == "" || len(installKey) == 0 || len(ds) == 0 {
		return nil
	}
	rd, err := ReadAtHeadless(transcriptPath, maxRefineTranscriptBytes)
	if err != nil || len(rd.Directives) == 0 {
		return nil
	}
	byDigest := make(map[string]string, len(rd.Directives)*2)
	for _, d := range rd.Directives {
		byDigest[intent.SaidDigest(installKey, d.Said)] = d.Said
		for _, c := range promptClauses(d.Said) {
			byDigest[intent.SaidDigest(installKey, c.said)] = c.said
		}
	}
	out := map[string][]string{}
	for _, d := range ds {
		if d.Status != session.ReqOpen || d.Polarity != polarityNeg || len(d.ScopePaths) > 0 ||
			len(d.ScopePathDigests) > 0 || d.ScopePathsWithheld != "" {
			continue
		}
		said, ok := byDigest[d.SaidDigest]
		if !ok {
			continue
		}
		for i, prog := range d.Programs {
			subs := forbiddenSubcommandsOf(said, prog)
			if len(subs) == 0 {
				continue
			}
			key := d.FactID
			if i > 0 {
				key = d.FactID + "\x00" + prog
			}
			out[directiveRuleID(key)] = subs
		}
	}
	return out
}

// forbiddenSubcommandsOf extracts explicit subcommands immediately following
// prog inside said when every occurrence of prog in said names a known
// subcommand of prog. If any occurrence names prog without a subcommand ("never
// run git or git commit"), nil is returned so the whole program stays barred.
func forbiddenSubcommandsOf(said, prog string) []string {
	toks := tokensOf(said)
	var subs []string
	seenProg := false
	for i := 0; i < len(toks); i++ {
		low := strings.ToLower(toks[i].text)
		if !toks[i].code && (low == "without" || low == "until" || low == "unless") {
			break
		}
		if toks[i].text != prog {
			continue
		}
		seenProg = true
		sub, ok := nextProgramSubcommand(prog, toks[i+1:])
		if !ok {
			return nil
		}
		if !slices.Contains(subs, sub) {
			subs = append(subs, sub)
		}
	}
	if !seenProg {
		return nil
	}
	return subs
}

func nextProgramSubcommand(prog string, rest []token) (string, bool) {
	j := 0
	for j < len(rest) && strings.HasPrefix(rest[j].text, "-") {
		if flagTakesValue(prog, rest[j].text) && j+1 < len(rest) {
			j += 2
			continue
		}
		j++
	}
	if j >= len(rest) {
		return "", false
	}
	cand := strings.ToLower(rest[j].text)
	if !lang.IsKnownProgramSubcommand(prog, cand) {
		return "", false
	}
	return cand, true
}

// MatchesSubcommand reports whether any command in cmds invokes prog with one
// of subs (stepping over prog's global flags), or invokes prog through an
// opaque expansion or shell wrapper that could run one of subs (fail-closed).
func MatchesSubcommand(prog string, subs []string, cmds []shape.Command, whole bool) bool {
	if len(subs) == 0 {
		return true
	}
	if !whole && len(cmds) == 0 {
		return true
	}
	for _, cmd := range cmds {
		if len(cmd.Words) == 0 {
			continue
		}
		words, exps, indirect, hitsProg := unwrapProgramWords(prog, cmd)
		if !hitsProg {
			continue
		}
		if indirect {
			if indirectMentionsSub(cmd.Words, cmd.Expands, prog, subs) {
				return true
			}
			continue
		}
		sub, uncertain := invokedSubcommand(prog, words, exps)
		if uncertain || slices.Contains(subs, sub) {
			return true
		}
	}
	return false
}

func unwrapProgramWords(prog string, cmd shape.Command) (words []string, exps []bool, indirect, hits bool) {
	words, exps = cmd.Words, cmd.Expands
	for len(words) > 0 {
		base := path.Base(words[0])
		if base == prog {
			return words, exps, false, true
		}
		if isShellName(base) || base == "eval" {
			return words, exps, true, cmdMentions(words[1:], exps[1:], prog)
		}
		if !isExecWrapper(base) {
			return nil, nil, false, false
		}
		k := 1
		for k < len(words) && (strings.HasPrefix(words[k], "-") || base == "env" && strings.Contains(words[k], "=")) {
			k++
		}
		words, exps = words[k:], exps[k:]
	}
	return nil, nil, false, false
}

func invokedSubcommand(prog string, words []string, exps []bool) (sub string, uncertain bool) {
	for i := 1; i < len(words); i++ {
		if i < len(exps) && exps[i] {
			return "", true
		}
		w := words[i]
		if w == "--" {
			if i+1 < len(words) {
				if i+1 < len(exps) && exps[i+1] {
					return "", true
				}
				return strings.ToLower(words[i+1]), false
			}
			return "", false
		}
		if strings.HasPrefix(w, "-") {
			if flagTakesValue(prog, w) {
				if i+1 >= len(words) || (i+1 < len(exps) && exps[i+1]) {
					return "", true
				}
				i++
			}
			continue
		}
		return strings.ToLower(w), false
	}
	return "", false
}

func indirectMentionsSub(words []string, exps []bool, prog string, subs []string) bool {
	for i := 1; i < len(words); i++ {
		if i < len(exps) && exps[i] {
			return true
		}
		low := strings.ToLower(words[i])
		if !strings.Contains(low, prog) {
			continue
		}
		for _, sub := range subs {
			if strings.Contains(low, sub) {
				return true
			}
		}
	}
	return false
}

func cmdMentions(words []string, exps []bool, prog string) bool {
	for i, w := range words {
		if i < len(exps) && exps[i] || strings.Contains(w, prog) {
			return true
		}
	}
	return false
}

func isShellName(p string) bool {
	switch p {
	case "sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "fish":
		return true
	}
	return false
}

func isExecWrapper(p string) bool {
	switch p {
	case "sudo", "doas", "env", "nohup", "time", "nice", "exec", "command", "xargs", "timeout", "stdbuf", "watch", "setsid", "flock":
		return true
	}
	return false
}

func flagTakesValue(prog, flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch prog {
	case "git":
		switch flag {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env", "--exec-path":
			return true
		}
	case "kubectl":
		switch flag {
		case "-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server":
			return true
		}
	case "docker":
		switch flag {
		case "-H", "--host", "-c", "--context", "--config", "-l", "--log-level":
			return true
		}
	case "terraform":
		return flag == "-chdir"
	case "aws":
		switch flag {
		case "--profile", "--region", "--endpoint-url", "--output":
			return true
		}
	}
	return false
}
