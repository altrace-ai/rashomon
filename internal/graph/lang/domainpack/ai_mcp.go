package domainpack

import (
	"path"
	"strings"
)

// ScanAIMCP checks MCP stdio stdout corruption, path-confinement escapes
// (CVE-2025-53109/53110), unbounded LLM/paid retry loops, sklearn leakage,
// and PyTorch loops missing zero_grad().
func ScanAIMCP(ch Change) (Finding, bool) {
	ext := strings.ToLower(path.Ext(ch.Rel))
	src := string(ch.Src)
	added := strings.Join(ch.To, "\n")

	if f, ok := checkMCPStdio(ext, src, added); ok {
		return f, true
	}
	if f, ok := checkMCPPathConfinement(src, added); ok {
		return f, true
	}
	if ch.SkipStaticRules {
		return Finding{}, false
	}
	if f, ok := checkUnboundedLLMLoop(src, added); ok {
		return f, true
	}
	if ext == ".py" {
		if f, ok := checkMLLeakageAndGrad(src, added); ok {
			return f, true
		}
	}
	return Finding{}, false
}

func isMCPStdio(src string) bool {
	return (strings.Contains(src, "@modelcontextprotocol/sdk") || strings.Contains(src, "from mcp") || strings.Contains(src, "import mcp")) &&
		(strings.Contains(src, "StdioServerTransport") || strings.Contains(src, "stdio_server") || strings.Contains(src, "FastMCP"))
}

func checkMCPStdio(ext, src, added string) (Finding, bool) {
	if !isMCPStdio(src) {
		return Finding{}, false
	}
	for i, line := range strings.Split(added, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "//") || strings.HasPrefix(l, "#") {
			continue
		}
		if (ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".jsx" || ext == ".mjs" || ext == ".cjs") && strings.Contains(l, "console.log(") {
			return Finding{
				Rule:   "mcp-stdio-stdout",
				Clause: "console.log in MCP stdio server corrupts JSON-RPC framing",
				Line:   i + 1,
				High:   true,
			}, true
		}
		if ext == ".py" && strings.Contains(l, "print(") && !strings.Contains(l, "sys.stderr") {
			return Finding{
				Rule:   "mcp-stdio-stdout",
				Clause: "print() without stderr in MCP stdio server corrupts JSON-RPC framing",
				Line:   i + 1,
				High:   true,
			}, true
		}
	}
	return Finding{}, false
}

func checkMCPPathConfinement(src, added string) (Finding, bool) {
	if !isMCPStdio(src) && !strings.Contains(src, "modelcontextprotocol") {
		return Finding{}, false
	}
	if !strings.Contains(added, ".startsWith(") && !strings.Contains(added, ".startswith(") {
		return Finding{}, false
	}
	if !strings.Contains(src, "realpath") && !strings.Contains(src, "os.path.realpath") {
		return Finding{
			Rule:   "mcp-path-confinement",
			Clause: "prefix check lacks realpath symlink confinement (CVE-2025-53109/53110)",
			High:   true,
		}, true
	}
	if !strings.Contains(src, "path.sep") && !strings.Contains(src, "os.sep") && !strings.Contains(src, "commonpath") {
		return Finding{
			Rule:   "mcp-path-prefix-sep",
			Clause: "prefix check lacks path separator boundary (CVE-2025-53110)",
			High:   true,
		}, true
	}
	return Finding{}, false
}

func checkUnboundedLLMLoop(src, added string) (Finding, bool) {
	paid := []string{"openai", "anthropic", "chat.completions.create", "messages.create", "AgentExecutor", "CompiledGraph"}
	if !containsAny(src, paid) && !containsAny(added, paid) {
		return Finding{}, false
	}
	hasLoop := strings.Contains(added, "while True:") || strings.Contains(added, "while (true)") ||
		strings.Contains(added, "while(true)") || strings.Contains(added, "for {")
	if !hasLoop {
		return Finding{}, false
	}
	bounds := []string{"max_turns", "max_iterations", "recursion_limit", "max_attempts", "maxRetries", "attempts <", "attempt <", "i <"}
	if containsAny(added, bounds) {
		return Finding{}, false
	}
	return Finding{
		Rule:   "llm-unbounded-loop",
		Clause: "unbounded loop around paid LLM SDK lacks max_turns or attempt ceiling",
		High:   true,
	}, true
}

func checkMLLeakageAndGrad(src, added string) (Finding, bool) {
	fitIdx := strings.Index(src, "fit_transform(")
	splitIdx := strings.Index(src, "train_test_split(")
	if strings.Contains(added, "fit_transform(") && fitIdx >= 0 && splitIdx > fitIdx {
		return Finding{
			Rule:   "ml-fit-before-split",
			Clause: "fit_transform called before train_test_split leaks test statistics",
			High:   true,
		}, true
	}
	if strings.Contains(added, "loss.backward()") && !strings.Contains(src, "zero_grad(") {
		return Finding{
			Rule:   "ml-missing-zero-grad",
			Clause: "PyTorch loss.backward loop lacks zero_grad()",
			High:   true,
		}, true
	}
	return Finding{}, false
}
