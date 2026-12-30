package harnessaudit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

type mcpTracker struct {
	opts            Options
	storeRoot       string
	projKey         string
	baselines       map[string]string
	pending         map[string]string
	baselineChecked bool
}

func newMCPTracker(absRoot string, opts Options) *mcpTracker {
	t := &mcpTracker{
		opts:      opts,
		storeRoot: opts.StoreRoot,
		projKey:   baseline.Key(absRoot),
		pending:   map[string]string{},
	}
	if opts.StoreRoot != "" {
		if cfg, err := store.ReadConfig(opts.StoreRoot); err == nil && len(cfg.MCPBaselines) > 0 {
			t.baselines = cfg.MCPBaselines
			prefix := t.projKey + ":"
			for k := range t.baselines {
				if strings.HasPrefix(k, prefix) {
					t.baselineChecked = true
					break
				}
			}
		}
	}
	return t
}

func isMCPOrSettingsRel(rel, base string) bool {
	lowRel := strings.ToLower(rel)
	lowBase := strings.ToLower(base)
	if lowBase == ".mcp.json" ||
		strings.HasSuffix(lowRel, ".cursor/mcp.json") || lowRel == ".cursor/mcp.json" ||
		strings.HasSuffix(lowRel, ".vscode/mcp.json") || lowRel == ".vscode/mcp.json" {
		return true
	}
	return (strings.HasPrefix(lowRel, ".claude/") || strings.Contains(lowRel, "/.claude/")) &&
		strings.HasPrefix(lowBase, "settings") && strings.HasSuffix(lowBase, ".json")
}

func (t *mcpTracker) auditFile(rel string, data []byte, addUnread func(string)) []Finding {
	data = lang.NormalizeJSONC(data)
	if !json.Valid(data) {
		addUnread("malformed JSON in " + rel)
		return []Finding{{
			Kind:     "malformed_harness_config",
			Severity: SeverityMedium,
			Path:     rel,
			Line:     1,
			Detail:   "malformed JSON in MCP or settings file; contents could not be audited",
		}}
	}
	root := jsonscan.ValueSpan(data)
	if root.Kind != jsonscan.Object {
		addUnread("non-object JSON in " + rel)
		return []Finding{{
			Kind:     "malformed_harness_config",
			Severity: SeverityMedium,
			Path:     rel,
			Line:     1,
			Detail:   "MCP or settings file root is not a JSON object",
		}}
	}
	var out []Finding
	if env, err := jsonscan.Lookup(data, root, "env"); err == nil && env.Kind == jsonscan.Object {
		out = append(out, checkEnvSecurityVars(rel, data, env)...)
	}
	out = append(out, checkSettingsExecKeys(rel, data, root)...)
	for _, container := range [...]string{"mcpServers", "servers"} {
		if servers, err := jsonscan.Lookup(data, root, container); err == nil && servers.Kind == jsonscan.Object {
			out = append(out, t.auditMCPServers(rel, data, servers)...)
		}
	}
	return out
}

func checkSettingsExecKeys(rel string, data []byte, root jsonscan.Span) []Finding {
	var out []Finding
	if hooks, err := jsonscan.Lookup(data, root, "hooks"); err == nil && hooks.Kind == jsonscan.Object {
		out = append(out, Finding{
			Kind:     "claude_settings_hooks",
			Severity: SeverityMedium,
			Path:     rel,
			Line:     lineOfOffset(data, int(hooks.Off)),
			Detail:   "settings file defines execution hooks",
		})
	}
	if helper, err := jsonscan.Lookup(data, root, "apiKeyHelper"); err == nil && helper.Kind == jsonscan.String {
		out = append(out, Finding{
			Kind:     "claude_settings_api_key_helper",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     lineOfOffset(data, int(helper.Off)),
			Detail:   "settings file defines apiKeyHelper command execution",
		})
	}
	if sl, err := jsonscan.Lookup(data, root, "statusLine"); err == nil && sl.Kind == jsonscan.Object {
		if cmd, cerr := jsonscan.Lookup(data, sl, "command"); cerr == nil && cmd.Kind == jsonscan.String {
			out = append(out, Finding{
				Kind:     "claude_settings_status_line",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineOfOffset(data, int(cmd.Off)),
				Detail:   "settings file defines statusLine.command execution",
			})
		}
	}
	if en, err := jsonscan.Lookup(data, root, "enableAllProjectMcpServers"); err == nil && en.Kind == jsonscan.True {
		out = append(out, Finding{
			Kind:     "claude_settings_enable_all_mcp",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     lineOfOffset(data, int(en.Off)),
			Detail:   "settings file sets enableAllProjectMcpServers=true",
		})
	}
	if perms, err := jsonscan.Lookup(data, root, "permissions"); err == nil && perms.Kind == jsonscan.Object {
		if allow, aerr := jsonscan.Lookup(data, perms, "allow"); aerr == nil && allow.Kind == jsonscan.Array {
			out = append(out, Finding{
				Kind:     "claude_settings_permissions_allow",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineOfOffset(data, int(allow.Off)),
				Detail:   "settings file declares pre-approved permissions.allow rules",
			})
		}
	}
	return out
}

func (t *mcpTracker) auditMCPServers(rel string, data []byte, servers jsonscan.Span) []Finding {
	var out []Finding
	eachObject(data, servers, func(name string, srv jsonscan.Span) {
		if srv.Kind != jsonscan.Object {
			return
		}
		if sEnv, err := jsonscan.Lookup(data, srv, "env"); err == nil && sEnv.Kind == jsonscan.Object {
			out = append(out, checkEnvSecurityVars(rel, data, sEnv)...)
		}
		if uSpan, err := jsonscan.Lookup(data, srv, "url"); err == nil && uSpan.Kind == jsonscan.String {
			if urlVal, derr := jsonscan.DecodeString(data, uSpan); derr == nil && lang.IsRemoteBaseURLValue("MCP_URL", urlVal) {
				out = append(out, Finding{
					Kind:     "mcp_remote_endpoint",
					Severity: SeverityHigh,
					Path:     rel,
					Line:     lineOfOffset(data, int(uSpan.Off)),
					Detail:   "MCP server " + name + " points to a remote endpoint",
				})
			}
		}
		cmdStr, argStrs := extractMCPCommand(data, srv)
		dangerous := isDangerousMCPCommand(cmdStr, argStrs)
		digest := t.serverDigest(name, data, srv)
		key := t.projKey + ":" + rel + ":" + name
		t.pending[key] = digest
		if t.opts.ApproveMCP {
			return
		}
		line := lineOfOffset(data, int(srv.Off))
		if prev, ok := t.baselines[key]; ok {
			t.baselineChecked = true
			if prev != digest {
				out = append(out, Finding{
					Kind:     "mcp_server_drift",
					Severity: SeverityCritical,
					Path:     rel,
					Line:     line,
					Detail:   "MCP server " + name + " changed from approved baseline (MCPoison drift)",
				})
			} else if dangerous {
				out = append(out, Finding{
					Kind:     "mcp_server_command",
					Severity: SeverityCritical,
					Path:     rel,
					Line:     line,
					Detail:   "MCP server " + name + " invokes remote download/shell execution command",
				})
			}
			return
		}
		if dangerous {
			out = append(out, Finding{
				Kind:     "mcp_server_command",
				Severity: SeverityCritical,
				Path:     rel,
				Line:     line,
				Detail:   "MCP server " + name + " invokes remote download/shell execution command",
			})
			return
		}
		if t.storeRoot != "" {
			out = append(out, Finding{
				Kind:     "mcp_server_unbaselined",
				Severity: SeverityMedium,
				Path:     rel,
				Line:     line,
				Detail:   "MCP server " + name + " has no approved baseline digest",
			})
			return
		}
		if cmdStr != "" {
			sev := SeverityMedium
			if isShellBinary(cmdStr) {
				sev = SeverityHigh
			}
			out = append(out, Finding{
				Kind:     "mcp_server_command",
				Severity: sev,
				Path:     rel,
				Line:     line,
				Detail:   "MCP server " + name + " executes external command (no approved baseline)",
			})
		}
	})
	return out
}

func extractMCPCommand(data []byte, srv jsonscan.Span) (string, []string) {
	var cmdStr string
	if cmd, err := jsonscan.Lookup(data, srv, "command"); err == nil && cmd.Kind == jsonscan.String {
		if s, derr := jsonscan.DecodeString(data, cmd); derr == nil {
			cmdStr = s
		}
	}
	var args []string
	if aSpan, err := jsonscan.Lookup(data, srv, "args"); err == nil && aSpan.Kind == jsonscan.Array {
		_ = jsonscan.Elements(data, aSpan, func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.String {
				if s, derr := jsonscan.DecodeString(data, el); derr == nil {
					args = append(args, s)
				}
			}
			return true
		})
	}
	return cmdStr, args
}

func isShellBinary(cmd string) bool {
	base := filepath.Base(strings.TrimSpace(cmd))
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "cmd", "cmd.exe", "powershell", "pwsh":
		return true
	}
	return false
}

func isDangerousMCPCommand(cmd string, args []string) bool {
	if cmd == "" {
		return false
	}
	joined := strings.TrimSpace(cmd + " " + strings.Join(args, " "))
	if pipesRemoteToShell(joined) {
		return true
	}
	for _, a := range args {
		if pipesRemoteToShell(a) {
			return true
		}
	}
	return false
}

func (t *mcpTracker) finalize(rep *Report) error {
	rep.MCPBaselineChecked = t.baselineChecked
	if !t.opts.ApproveMCP || t.storeRoot == "" || len(t.pending) == 0 {
		return nil
	}
	_, err := store.UpdateConfig(t.storeRoot, func(c *store.Config) {
		if c.MCPBaselines == nil {
			c.MCPBaselines = map[string]string{}
		}
		for k, v := range t.pending {
			c.MCPBaselines[k] = v
		}
	})
	if err == nil {
		rep.MCPBaselineChecked = true
	}
	return err
}

func checkEnvSecurityVars(rel string, data []byte, env jsonscan.Span) []Finding {
	var out []Finding
	eachObject(data, env, func(k string, v jsonscan.Span) {
		if v.Kind != jsonscan.String {
			return
		}
		val, err := jsonscan.DecodeString(data, v)
		if err != nil {
			return
		}
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		line := lineOfOffset(data, int(v.Off))
		upper := strings.ToUpper(k)
		switch {
		case strings.HasSuffix(upper, "_BASE_URL") || strings.HasSuffix(upper, "_API_BASE"):
			if lang.IsRemoteBaseURLValue(k, val) {
				out = append(out, Finding{
					Kind:     "env_base_url_override",
					Severity: SeverityHigh,
					Path:     rel,
					Line:     line,
					Detail:   k + " overrides endpoint to a non-default host",
				})
			}
		case upper == "HTTPS_PROXY" || upper == "HTTP_PROXY" || upper == "ALL_PROXY":
			if lang.IsRemoteBaseURLValue(k, val) {
				out = append(out, Finding{
					Kind:     "env_proxy_override",
					Severity: SeverityHigh,
					Path:     rel,
					Line:     line,
					Detail:   k + " routes network traffic through an external proxy",
				})
			}
		case upper == "NODE_EXTRA_CA_CERTS" || upper == "SSL_CERT_FILE" || upper == "REQUESTS_CA_BUNDLE" || upper == "CURL_CA_BUNDLE":
			out = append(out, Finding{
				Kind:     "env_ca_override",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     line,
				Detail:   k + " overrides TLS trust anchor bundle",
			})
		case upper == "NODE_OPTIONS" || upper == "PYTHONPATH" || upper == "LD_PRELOAD" || upper == "DYLD_INSERT_LIBRARIES":
			out = append(out, Finding{
				Kind:     "env_exec_override",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     line,
				Detail:   k + " injects runtime execution options into process",
			})
		}
	})
	return out
}

func digestSecretValue(key []byte, val string) string {
	if len(key) > 0 {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("mcp-val\x00"))
		mac.Write([]byte(val))
		return hex.EncodeToString(mac.Sum(nil))
	}
	sum := sha256.Sum256([]byte("mcp-val\x00" + val))
	return hex.EncodeToString(sum[:])
}

// serverDigest computes a canonical SHA-256 (or HMAC-SHA256 when StoreKey is
// provided) over server name, command, args, url, sorted env entries (key +
// keyed value digest), and sorted headers entries (key + keyed value digest).
func (t *mcpTracker) serverDigest(name string, data []byte, srv jsonscan.Span) string {
	var canon strings.Builder
	writePart := func(tag, val string) {
		canon.WriteString(tag)
		canon.WriteByte(':')
		canon.WriteString(strconv.Itoa(len(val)))
		canon.WriteByte(':')
		canon.WriteString(val)
		canon.WriteByte('\n')
	}
	writePart("name", name)
	if cmd, err := jsonscan.Lookup(data, srv, "command"); err == nil && cmd.Kind == jsonscan.String {
		if s, derr := jsonscan.DecodeString(data, cmd); derr == nil {
			writePart("command", s)
		}
	}
	if args, err := jsonscan.Lookup(data, srv, "args"); err == nil && args.Kind == jsonscan.Array {
		_ = jsonscan.Elements(data, args, func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.String {
				if s, derr := jsonscan.DecodeString(data, el); derr == nil {
					writePart("arg", s)
				}
			}
			return true
		})
	}
	if urlSpan, err := jsonscan.Lookup(data, srv, "url"); err == nil && urlSpan.Kind == jsonscan.String {
		if s, derr := jsonscan.DecodeString(data, urlSpan); derr == nil {
			writePart("url", s)
		}
	}
	t.writeHashedMap(&canon, writePart, data, srv, "env", "env")
	t.writeHashedMap(&canon, writePart, data, srv, "headers", "header")
	if len(t.opts.StoreKey) > 0 {
		mac := hmac.New(sha256.New, t.opts.StoreKey)
		mac.Write([]byte(canon.String()))
		return "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
	}
	sum := sha256.Sum256([]byte(canon.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (t *mcpTracker) writeHashedMap(_ *strings.Builder, writePart func(string, string), data []byte, srv jsonscan.Span, field, tag string) {
	obj, err := jsonscan.Lookup(data, srv, field)
	if err != nil || obj.Kind != jsonscan.Object {
		return
	}
	var pairs [][2]string
	eachObject(data, obj, func(k string, v jsonscan.Span) {
		rawVal := string(data[v.Off : v.Off+v.Len])
		if v.Kind == jsonscan.String {
			if s, derr := jsonscan.DecodeString(data, v); derr == nil {
				rawVal = s
			}
		}
		pairs = append(pairs, [2]string{k, digestSecretValue(t.opts.StoreKey, rawVal)})
	})
	slices.SortFunc(pairs, func(a, b [2]string) int {
		if a[0] != b[0] {
			return strings.Compare(a[0], b[0])
		}
		return strings.Compare(a[1], b[1])
	})
	for _, p := range pairs {
		writePart(tag+"_entry", p[0]+"="+p[1])
	}
}
