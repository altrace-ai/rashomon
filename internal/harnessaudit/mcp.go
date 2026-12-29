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
	opts      Options
	projKey   string
	baselines map[string]string
	pending   map[string]string
}

func newMCPTracker(absRoot string, opts Options) *mcpTracker {
	t := &mcpTracker{
		opts:    opts,
		projKey: baseline.Key(absRoot),
		pending: map[string]string{},
	}
	if opts.StoreRoot != "" {
		if cfg, err := store.ReadConfig(opts.StoreRoot); err == nil && len(cfg.MCPBaselines) > 0 {
			t.baselines = cfg.MCPBaselines
		}
	}
	return t
}

func isMCPOrSettingsRel(rel, base string) bool {
	if base == ".mcp.json" || strings.HasSuffix(rel, ".cursor/mcp.json") || rel == ".cursor/mcp.json" {
		return true
	}
	return (strings.HasPrefix(rel, ".claude/") || strings.Contains(rel, "/.claude/")) &&
		strings.HasPrefix(base, "settings") && strings.HasSuffix(base, ".json")
}

func (t *mcpTracker) auditFile(rel string, data []byte) []Finding {
	if !json.Valid(data) {
		return nil
	}
	root := jsonscan.ValueSpan(data)
	if root.Kind != jsonscan.Object {
		return nil
	}
	var out []Finding
	if env, err := jsonscan.Lookup(data, root, "env"); err == nil && env.Kind == jsonscan.Object {
		out = append(out, checkEnvBaseURLs(rel, data, env)...)
	}
	if hooks, err := jsonscan.Lookup(data, root, "hooks"); err == nil && hooks.Kind == jsonscan.Object {
		out = append(out, Finding{
			Kind:     "claude_settings_hooks",
			Severity: SeverityMedium,
			Path:     rel,
			Line:     lineOfOffset(data, int(hooks.Off)),
			Detail:   "settings file defines execution hooks",
		})
	}
	if servers, err := jsonscan.Lookup(data, root, "mcpServers"); err == nil && servers.Kind == jsonscan.Object {
		eachObject(data, servers, func(name string, srv jsonscan.Span) {
			if srv.Kind != jsonscan.Object {
				return
			}
			if sEnv, err := jsonscan.Lookup(data, srv, "env"); err == nil && sEnv.Kind == jsonscan.Object {
				out = append(out, checkEnvBaseURLs(rel, data, sEnv)...)
			}
			digest := t.serverDigest(name, data, srv)
			key := t.projKey + ":" + rel + ":" + name
			t.pending[key] = digest
			if t.opts.ApproveMCP {
				return
			}
			if prev, ok := t.baselines[key]; ok {
				if prev != digest {
					out = append(out, Finding{
						Kind:     "mcp_server_drift",
						Severity: SeverityCritical,
						Path:     rel,
						Line:     lineOfOffset(data, int(srv.Off)),
						Detail:   "MCP server " + name + " changed from approved baseline (MCPoison drift)",
					})
				}
			} else if t.opts.StoreRoot != "" {
				out = append(out, Finding{
					Kind:     "mcp_server_unbaselined",
					Severity: SeverityMedium,
					Path:     rel,
					Line:     lineOfOffset(data, int(srv.Off)),
					Detail:   "MCP server " + name + " has no approved baseline digest",
				})
			}
		})
	}
	return out
}

func (t *mcpTracker) finalize(_ *Report) error {
	if !t.opts.ApproveMCP || t.opts.StoreRoot == "" || len(t.pending) == 0 {
		return nil
	}
	_, err := store.UpdateConfig(t.opts.StoreRoot, func(c *store.Config) {
		if c.MCPBaselines == nil {
			c.MCPBaselines = map[string]string{}
		}
		for k, v := range t.pending {
			c.MCPBaselines[k] = v
		}
	})
	return err
}

func checkEnvBaseURLs(rel string, data []byte, env jsonscan.Span) []Finding {
	var out []Finding
	eachObject(data, env, func(k string, v jsonscan.Span) {
		if !strings.HasSuffix(k, "_BASE_URL") || v.Kind != jsonscan.String {
			return
		}
		val, err := jsonscan.DecodeString(data, v)
		if err != nil {
			return
		}
		if lang.IsRemoteBaseURLValue(k, val) {
			out = append(out, Finding{
				Kind:     "env_base_url_override",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineOfOffset(data, int(v.Off)),
				Detail:   k + " overrides endpoint to a non-default host",
			})
		}
	})
	return out
}

// serverDigest computes a canonical SHA-256 (or HMAC-SHA256 when StoreKey is
// provided) over server name, command, args, url, and sorted env key names ONLY.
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
	if env, err := jsonscan.Lookup(data, srv, "env"); err == nil && env.Kind == jsonscan.Object {
		var envNames []string
		eachObject(data, env, func(k string, _ jsonscan.Span) {
			envNames = append(envNames, k)
		})
		slices.Sort(envNames)
		for _, k := range envNames {
			writePart("env_name", k)
		}
	}
	if len(t.opts.StoreKey) > 0 {
		mac := hmac.New(sha256.New, t.opts.StoreKey)
		mac.Write([]byte(canon.String()))
		return "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
	}
	sum := sha256.Sum256([]byte(canon.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// eachObject iterates key/value pairs in a validated JSON object span without
// encoding/json Unmarshal or Decoder (RES-5).
func eachObject(buf []byte, obj jsonscan.Span, fn func(key string, val jsonscan.Span)) {
	if obj.Kind != jsonscan.Object || obj.Off < 0 || int(obj.Off+obj.Len) > len(buf) {
		return
	}
	end := int(obj.Off + obj.Len)
	i := skipWS(buf, int(obj.Off)+1)
	for i < end && buf[i] != '}' {
		if buf[i] != '"' {
			return
		}
		kEnd, ok := skipJSONString(buf, i)
		if !ok || kEnd >= end {
			return
		}
		keySpan := jsonscan.Span{Off: int32(i), Len: int32(kEnd - i), Kind: jsonscan.String}
		key, err := jsonscan.DecodeString(buf, keySpan)
		if err != nil {
			return
		}
		i = skipWS(buf, kEnd)
		if i >= end || buf[i] != ':' {
			return
		}
		i = skipWS(buf, i+1)
		if i >= end {
			return
		}
		vEnd, ok := skipJSONValue(buf, i)
		if !ok || vEnd > end {
			return
		}
		fn(key, jsonscan.Span{Off: int32(i), Len: int32(vEnd - i), Kind: jsonKindOf(buf[i])})
		i = skipWS(buf, vEnd)
		if i < end && buf[i] == ',' {
			i = skipWS(buf, i+1)
		}
	}
}

func skipWS(buf []byte, i int) int {
	for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t' || buf[i] == '\n' || buf[i] == '\r') {
		i++
	}
	return i
}

func skipJSONString(buf []byte, i int) (int, bool) {
	j := i + 1
	for j < len(buf) {
		if buf[j] == '\\' {
			j += 2
			continue
		}
		if buf[j] == '"' {
			return j + 1, true
		}
		j++
	}
	return len(buf), false
}

func skipJSONValue(buf []byte, i int) (int, bool) {
	switch buf[i] {
	case '"':
		return skipJSONString(buf, i)
	case '{', '[':
		depth := 0
		for i < len(buf) {
			switch buf[i] {
			case '"':
				e, ok := skipJSONString(buf, i)
				if !ok {
					return len(buf), false
				}
				i = e
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return len(buf), false
	}
	j := i
	for j < len(buf) && buf[j] != ' ' && buf[j] != '\t' && buf[j] != '\n' && buf[j] != '\r' &&
		buf[j] != ',' && buf[j] != '}' && buf[j] != ']' {
		j++
	}
	return j, j > i
}

func jsonKindOf(c byte) jsonscan.Kind {
	switch {
	case c == '"':
		return jsonscan.String
	case c == '{':
		return jsonscan.Object
	case c == '[':
		return jsonscan.Array
	case c == 't':
		return jsonscan.True
	case c == 'f':
		return jsonscan.False
	case c == 'n':
		return jsonscan.Null
	case c == '-' || (c >= '0' && c <= '9'):
		return jsonscan.Number
	}
	return jsonscan.Absent
}

var _ = filepath.Base
