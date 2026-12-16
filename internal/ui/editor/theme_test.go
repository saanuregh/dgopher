package editor

import (
	"testing"

	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// The editor's colors are the palette's and the theme's; kinds the
// palette does not color are the text's, not GitHub's.
func TestThemeFromPalette(t *testing.T) {
	th := ui.DarkTheme()
	pal := &widgets.Palette{
		EditorBg:   s.Hex("#101010"),
		LineNumber: s.Hex("#202020"),
		Syntax: map[sqltext.Kind]s.Color{
			sqltext.Keyword:     s.Hex("#300000"),
			sqltext.String:      s.Hex("#003000"),
			sqltext.Number:      s.Hex("#000030"),
			sqltext.Comment:     s.Hex("#303000"),
			sqltext.QuotedIdent: s.Hex("#003030"),
			sqltext.Param:       s.Hex("#300030"),
			sqltext.Operator:    s.Hex("#303030"),
		},
	}
	ct := themeFrom(th, pal)
	for name, c := range map[string][2]s.Color{
		"background":  {ct.Background, pal.EditorBg},
		"line number": {ct.LineNumber, pal.LineNumber},
		"text":        {ct.Text, th.Text},
		"cursor":      {ct.Cursor, th.Accent},
		"selection":   {ct.Selection, th.Selection},
		"error":       {ct.Error, th.Danger},
		"function":    {ct.Tokens[code.TokenFunction].Color, th.Text},
		"type":        {ct.Tokens[code.TokenType].Color, th.Text},
		"constant":    {ct.Tokens[code.TokenConstant].Color, pal.Syntax[sqltext.Keyword]},
		"punctuation": {ct.Tokens[code.TokenPunctuation].Color, pal.Syntax[sqltext.Operator]},
	} {
		if c[0] != c[1] {
			t.Errorf("%s is %v, want %v", name, c[0], c[1])
		}
	}
	for kind, want := range pal.Syntax {
		if got := ct.Tokens[tokenKind(kind)].Color; got != want {
			t.Errorf("sqltext kind %v is %v, want %v", kind, got, want)
		}
	}
}
