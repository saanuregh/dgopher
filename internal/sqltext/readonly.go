package sqltext

import "strings"

// tokensDisableReadOnly reports whether a statement's tokens under one
// quoting rule could turn a session's read-only mode off: SET and
// BEGIN … READ WRITE, set_config(), the settings that hold read-only mode
// (including DuckDB's access_mode), and an ATTACH's READ_WRITE.
func tokensDisableReadOnly(toks []Token, d Dialect) bool {
	prevRead := false
	for _, t := range toks {
		var raw string
		switch t.Kind {
		case Whitespace, Comment:
			continue
		case String, QuotedIdent:
			raw = fastDecodeQuoted(t.Text, d)
		default:
			raw = t.Text
		}
		if wordDisablesReadOnly(raw, prevRead) {
			return true
		}
		prevRead = isReadWord(raw)
	}
	return false
}

// fastDecodeQuoted returns a slice of text without outer quotes when no
// escape or prefix decoding can affect read-only keyword matching,
// falling back to DecodeQuoted otherwise.
func fastDecodeQuoted(text string, d Dialect) string {
	if len(text) >= 2 && strings.IndexByte(text, '\\') < 0 {
		c0, cLast := text[0], text[len(text)-1]
		if (c0 == '\'' || c0 == '"' || c0 == '`') && cLast == c0 || c0 == '[' && cLast == ']' {
			return text[1 : len(text)-1]
		}
	}
	return DecodeQuoted(text, d)
}

func wordDisablesReadOnly(raw string, prevRead bool) bool {
	n := len(raw)
	if n < 5 {
		return false
	}
	if prevRead && n == 5 && equalFoldASCII(raw, "write") {
		return true
	}
	if n == 7 && equalFoldASCII(raw, "uescape") {
		return true
	}
	if n == 10 && equalFoldASCII(raw, "set_config") {
		return true
	}
	for i := 0; i < n; i++ {
		c := raw[i]
		if c >= 0x80 {
			return wordDisablesReadOnlySlow(raw, prevRead)
		}
		rem := n - i
		if rem < 8 {
			continue
		}
		switch c | 0x20 {
		case 'r':
			if equalFoldASCII(raw[i:i+8], "readonly") ||
				rem >= 9 && equalFoldASCII(raw[i:i+9], "read_only") ||
				rem >= 10 && equalFoldASCII(raw[i:i+10], "read_write") {
				return true
			}
		case 'q':
			if rem >= 10 && equalFoldASCII(raw[i:i+10], "query_only") {
				return true
			}
		case 'a':
			if rem >= 11 && equalFoldASCII(raw[i:i+11], "access_mode") {
				return true
			}
		}
	}
	return false
}

func wordDisablesReadOnlySlow(raw string, prevRead bool) bool {
	w := strings.ToLower(raw)
	switch {
	case w == "uescape",
		strings.Contains(w, "read_only"), strings.Contains(w, "readonly"), strings.Contains(w, "query_only"),
		strings.Contains(w, "access_mode"), strings.Contains(w, "read_write"),
		w == "set_config", prevRead && w == "write":
		return true
	}
	return false
}

func isReadWord(raw string) bool {
	return len(raw) == 4 && equalFoldASCII(raw, "read")
}

func asciiLowerByte(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func equalFoldASCII(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := 0; i < len(lower); i++ {
		if asciiLowerByte(s[i]) != lower[i] {
			return false
		}
	}
	return true
}
