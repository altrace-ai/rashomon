package harnessaudit

import "github.com/altrace-ai/rashomon/v2/internal/jsonscan"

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
