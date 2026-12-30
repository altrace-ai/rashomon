package main

import "strings"

var strikeMCPHandoffKeywords = [...]string{
	"pull_request",
	"merge_request",
	"push_files",
	"git_push",
	"push_branch",
	"merge_branch",
	"create_pr",
	"merge_pr",
	"create_mr",
	"merge_mr",
}

func isStrikeMCPHandoff(tool string) bool {
	low := strings.ToLower(tool)
	for _, kw := range strikeMCPHandoffKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// isStrikeMCPHandoffBytes is the zero-allocation byte-slice form of
// isStrikeMCPHandoff used by pretoolConcerns on the PreToolUse fast path.
func isStrikeMCPHandoffBytes(tool []byte) bool {
	for _, kw := range strikeMCPHandoffKeywords {
		if containsFoldASCII(tool, kw) {
			return true
		}
	}
	return false
}

func containsFoldASCII(haystack []byte, needle string) bool {
	n := len(needle)
	if n == 0 || len(haystack) < n {
		return false
	}
	for i := 0; i <= len(haystack)-n; i++ {
		match := true
		for j := 0; j < n; j++ {
			b := haystack[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
