package dataview

import (
	"slices"
	"strings"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

// filterSuggestions are what the filter bar offers: the recent filters
// when it is empty, else the columns whose names start with the name
// typed before the caret, a rune offset.
func filterSuggestions(d db.Dialect, text string, caret int, cols []db.ColumnInfo, history []string) []string {
	if strings.TrimSpace(text) == "" {
		return history
	}
	start, end := filterNameRange(d, text, caret)
	word := string([]rune(text)[start:end])
	if word == "" {
		return nil
	}
	var out []string
	for _, c := range cols {
		if strings.HasPrefix(strings.ToLower(c.Name), strings.ToLower(word)) && !strings.EqualFold(c.Name, word) {
			out = append(out, c.Name)
		}
	}
	return out
}

// filterNameRange is the name typed before the caret, as rune offsets. A
// column completion replaces it but keeps the rest of the word after the
// caret, since the name may be typed in front of other text.
func filterNameRange(d db.Dialect, text string, caret int) (start, end int) {
	runes := []rune(text)
	end = min(max(caret, 0), len(runes))
	at := sqltext.NameStart(text, len(string(runes[:end])), db.LexDialect(d.Engine()))
	return utf8.RuneCountInString(text[:at]), end
}

// completeFilter is the edit a chosen suggestion makes. A column name
// replaces the name typed before the caret, and an opening quote typed
// before that, quoted where the engine needs it. A recent filter replaces
// all of the text, as it was typed: the choice, not the text, says which
// it is, since a key typed in the frame of Enter leaves the recent
// filters shown.
func completeFilter(d db.Dialect, text string, caret int, choice string, cols []db.ColumnInfo) (start, end int, insert string) {
	if !slices.ContainsFunc(cols, func(c db.ColumnInfo) bool { return c.Name == choice }) {
		return 0, utf8.RuneCountInString(text), choice
	}
	start, end = filterNameRange(d, text, caret)
	if open, _ := utf8.DecodeRuneInString(d.Quote("")); start > 0 && []rune(text)[start-1] == open {
		start--
	}
	return start, end, db.QuoteIfNeeded(d, choice)
}
