package reconcile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	errConfigDepth  = errors.New("config exceeds max nesting depth")
	errConfigKeyLen = errors.New("config key exceeds max byte length")
	errBadJSON      = errors.New("invalid JSON config")
)

// parseJSONKVs streams JSON tokens using encoding/json so minified JSON parses
// accurately while enforcing strict depth, key-length, and KV-count caps.
func parseJSONKVs(body string) ([]rawKV, bool, error) {
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", errBadJSON, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return nil, false, errBadJSON
	}
	var out []rawKV
	var truncated bool
	if err := walkJSONContainer(dec, delim, "", 1, &out, &truncated); err != nil {
		return nil, truncated, err
	}
	return out, truncated, nil
}

func walkJSONContainer(dec *json.Decoder, open json.Delim, prefix string, depth int, out *[]rawKV, truncated *bool) error {
	if depth > MaxParseDepth {
		return errConfigDepth
	}
	if open == '{' {
		return walkJSONObj(dec, prefix, depth, out, truncated)
	}
	return walkJSONArr(dec, prefix, depth, out, truncated)
}

func walkJSONObj(dec *json.Decoder, prefix string, depth int, out *[]rawKV, truncated *bool) error {
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: %v", errBadJSON, err)
		}
		k, ok := keyTok.(string)
		if !ok {
			return errBadJSON
		}
		fk := joinKey(prefix, k)
		if len(fk) > MaxKeyBytes {
			return errConfigKeyLen
		}
		if err := readJSONVal(dec, fk, depth, out, truncated); err != nil {
			return err
		}
		if *truncated {
			return nil
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return errBadJSON
	}
	return nil
}

func walkJSONArr(dec *json.Decoder, prefix string, depth int, out *[]rawKV, truncated *bool) error {
	idx := 0
	for dec.More() {
		fk := joinKey(prefix, fmt.Sprintf("[%d]", idx))
		idx++
		if len(fk) > MaxKeyBytes {
			return errConfigKeyLen
		}
		if err := readJSONVal(dec, fk, depth, out, truncated); err != nil {
			return err
		}
		if *truncated {
			return nil
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim(']') {
		return errBadJSON
	}
	return nil
}

func readJSONVal(dec *json.Decoder, fk string, depth int, out *[]rawKV, truncated *bool) error {
	tok, err := dec.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return errBadJSON
		}
		return fmt.Errorf("%w: %v", errBadJSON, err)
	}
	switch v := tok.(type) {
	case json.Delim:
		if v == '{' || v == '[' {
			return walkJSONContainer(dec, v, fk, depth+1, out, truncated)
		}
		return errBadJSON
	case nil:
		return nil
	case string:
		return appendBoundedKV(out, fk, v, truncated)
	case json.Number:
		return appendBoundedKV(out, fk, v.String(), truncated)
	case bool:
		if v {
			return appendBoundedKV(out, fk, "true", truncated)
		}
		return appendBoundedKV(out, fk, "false", truncated)
	}
	return nil
}

func appendBoundedKV(out *[]rawKV, k, v string, truncated *bool) error {
	if len(k) > MaxKeyBytes {
		return errConfigKeyLen
	}
	if len(*out) >= MaxKeysPerTenant {
		*truncated = true
		return nil
	}
	*out = append(*out, rawKV{key: k, val: v})
	return nil
}

// parseINIKVs parses .cfg / .conf key=value files with optional [section] headers.
func parseINIKVs(body string) ([]rawKV, bool, error) {
	var out []rawKV
	var truncated bool
	section := ""
	for line := range strings.Lines(body) {
		t := strings.TrimSpace(stripINIComment(line))
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			section = strings.TrimSpace(t[1 : len(t)-1])
			if len(section) > MaxKeyBytes {
				return nil, truncated, errConfigKeyLen
			}
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		fk := joinKey(section, k)
		if err := appendBoundedKV(&out, fk, unquoteScalar(v), &truncated); err != nil {
			return nil, truncated, err
		}
		if truncated {
			break
		}
	}
	return out, truncated, nil
}

func stripINIComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if (c == '"' || c == '\'') && isQuoteStart(line, i) {
			quote = c
			continue
		}
		if (c == '#' || c == ';') && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}
