package redact

import (
	"strings"
)

// mayContainFold reports whether s may hold one of the lowercase ASCII
// words, matched as (?i) matches them, so a regular expression that needs
// the word can be skipped when it is false. A text with ſ or K, which
// (?i) folds to s and k, is reported as a match.
func mayContainFold(s string, words ...string) bool {
	if strings.Contains(s, "\u017f") || strings.Contains(s, "\u212a") {
		return true
	}
	for _, w := range words {
		for i := 0; i+len(w) <= len(s); i++ {
			if asciiLower(s[i]) == w[0] && asciiEqualFold(s[i:i+len(w)], w) {
				return true
			}
		}
	}
	return false
}

func asciiEqualFold(s, lower string) bool {
	for i := 0; i < len(lower); i++ {
		if asciiLower(s[i]) != lower[i] {
			return false
		}
	}
	return true
}

func asciiLower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
