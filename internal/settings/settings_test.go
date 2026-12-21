package settings

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestValueFormats(t *testing.T) {
	f := ViewFormat{GroupNumbers: true, BoolTicks: true, Binary: "base64", NullText: "[NULL]", Dates: "short"}
	when := time.Date(2026, 10, 8, 14, 5, 0, 0, time.UTC)
	cases := []struct {
		v    any
		want string
	}{
		{int64(1234567), "1,234,567"},
		{-9876.5, "-9,876.5"},
		{"12345", "12345"}, // text stays as it is
		{true, "✓"},
		{false, "✗"},
		{[]byte{0, 1, 2}, "AAEC"},
		{nil, "[NULL]"},
		{when, "Oct 8, 2026 14:05"},
	}
	for _, tc := range cases {
		if got := f.Format(tc.v); got != tc.want {
			t.Errorf("%#v: %q, want %q", tc.v, got, tc.want)
		}
	}
	if got := (ViewFormat{}).Format(int64(1234567)); got != "1234567" {
		t.Errorf("default ungrouped: %q", got)
	}
	if got := (ViewFormat{Binary: "hex"}).Format([]byte("hi")); got != `\x6869` {
		t.Errorf("hex: %q", got)
	}
}

func TestViewFormatDefaultUngroupedAndIdentifierColumns(t *testing.T) {
	withRegion(t, "")

	// Default ViewFormat leaves numbers ungrouped.
	if got := (ViewFormat{}).Format(int64(10000001)); got != "10000001" {
		t.Fatalf("default Format(10000001) = %q, want 10000001", got)
	}
	// Opt-in GroupNumbers formats with thousands separators.
	grouped := ViewFormat{GroupNumbers: true}
	if got := grouped.Format(int64(10000001)); got != "10,000,001" {
		t.Fatalf("grouped Format(10000001) = %q, want 10,000,001", got)
	}

	// IsIdentifierColumn matches identifier/code/year/port/sequence suffixes only.
	for _, name := range []string{
		"id", "ID", "cycle_id", "scrip_code", "order_no", "userId", "userID",
		"fiscal_year", "port", "HTTPPort", "zip", "postal", "order-num",
		"invoiceNumber", "row_seq", "api_key", "parent_fk", "table_pk",
		"order_ref", "row_hash", "unix_epoch", "created_ts", "updated_ms", "event_ns",
		"worker_pid", "tag_ids", "region_codes",
	} {
		if !IsIdentifierColumn(name) {
			t.Errorf("IsIdentifierColumn(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"", "quantity", "margin", "underlying", "amount", "price",
		"count", "total", "balance", "revenue", "valid", "paid", "id_count", "year_revenue",
	} {
		if IsIdentifierColumn(name) {
			t.Errorf("IsIdentifierColumn(%q) = true, want false", name)
		}
	}

	// FormatColumn skips grouping for integer PK/FK and identifier columns when GroupNumbers is on.
	for _, tc := range []struct {
		v     any
		col   string
		isKey bool
		want  string
	}{
		{int64(10000001), "cycle_id", false, "10000001"},
		{int64(221920), "scrip_code", false, "221920"},
		{int64(42000), "id", false, "42000"},
		{int64(98765), "userId", false, "98765"},
		{int64(5432), "port", false, "5432"},
		{int64(2026), "year", false, "2026"},
		{int64(10000001), "amount", true, "10000001"},
		{int64(25139250), "underlying", false, "25,139,250"},
		{int64(150000), "margin", false, "150,000"},
		{int64(99000), "amount", false, "99,000"},
		{float64(12345.67), "cycle_id", false, "12,345.67"},
		{float64(12345.67), "id", true, "12,345.67"},
	} {
		if got := grouped.FormatColumn(tc.v, tc.col, tc.isKey); got != tc.want {
			t.Errorf("FormatColumn(%#v, %q, key=%v) = %q, want %q", tc.v, tc.col, tc.isKey, got, tc.want)
		}
	}
}

func TestExportLimit(t *testing.T) {
	for p, want := range map[ExportPrefs]int{
		{}:                               DefaultExportRowLimit,
		{RowLimit: 500}:                  500,
		{Unlimited: true}:                0,
		{RowLimit: 500, Unlimited: true}: 0,
	} {
		if got := p.Limit(); got != want {
			t.Errorf("%+v: %d, want %d", p, got, want)
		}
	}
}

// Only plain decimals are grouped: a date or Infinity stays as written.
func TestReadableNumber(t *testing.T) {
	for in, want := range map[string]string{"987949": "987,949", "-1234.5": "-1,234.5", "15": "15", "2024-01-01": "2024-01-01", "+Inf": "+Inf", "1e+06": "1e+06"} {
		if got := ReadableNumber(in); got != want {
			t.Errorf("ReadableNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

// The grids' text, until a size is set, is the size of what is read
// everywhere else; a size set is kept.
func TestGridTextDefaultsToThirteen(t *testing.T) {
	if got := (Settings{}).GridFontSize(); got != 13 {
		t.Errorf("the grids' text is %v by default, want 13", got)
	}
	if got := (Settings{GridFont: 12.5}).GridFontSize(); got != 12.5 {
		t.Errorf("a size set to 12.5 reads %v", got)
	}
}

// An added ACP agent gets a unique name from its label; removing it
// takes its consent, model and effort with it.
func TestChatAgents(t *testing.T) {
	preset := func(name string) bool { return name == "acp:gemini" }
	var s Settings
	for _, tc := range []struct{ label, want string }{
		{"Gemini CLI", "acp:gemini-cli"},
		{"Gemini CLI", "acp:gemini-cli-2"},
		{"gemini", "acp:gemini-2"}, // a preset holds acp:gemini
		{"!!", "acp:agent"},
		{"", "acp:agent-2"},
	} {
		a := s.AddChatAgent(tc.label, []string{"x", "--acp"}, preset)
		if a.Name != tc.want {
			t.Errorf("AddChatAgent(%q) named %q, want %q", tc.label, a.Name, tc.want)
		}
	}
	if len(s.ChatAgents) != 5 || s.ChatAgents[0].Label != "Gemini CLI" || !slices.Equal(s.ChatAgents[0].Command, []string{"x", "--acp"}) {
		t.Fatalf("agents %+v", s.ChatAgents)
	}

	if s.ChatAgentAllowed("acp:gemini-cli") {
		t.Fatal("allowed before consent")
	}
	if !s.AllowChatAgent("acp:gemini-cli") || s.AllowChatAgent("acp:gemini-cli") {
		t.Fatal("AllowChatAgent reports no change once allowed")
	}
	if !s.ChatAgentAllowed("acp:gemini-cli") {
		t.Fatal("not allowed after consent")
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Settings
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.ChatAgents, s.ChatAgents) || !slices.Equal(back.ChatAgentsAllowed, s.ChatAgentsAllowed) {
		t.Fatalf("round trip: %+v %v", back.ChatAgents, back.ChatAgentsAllowed)
	}

	s.ChatModels = map[string]string{"acp:gemini-cli": "m", "claude": "opus"}
	s.ChatEfforts = map[string]string{"acp:gemini-cli": "high"}
	s.ChatProvider = "acp:gemini-cli"
	if !s.RemoveChatAgent("acp:gemini-cli") || s.RemoveChatAgent("acp:gemini-cli") {
		t.Fatal("RemoveChatAgent reports no change once removed")
	}
	if s.ChatAgentAllowed("acp:gemini-cli") || s.ChatProvider != "" || s.ChatModels["acp:gemini-cli"] != "" || s.ChatEfforts["acp:gemini-cli"] != "" || s.ChatModels["claude"] != "opus" {
		t.Fatalf("after remove: allowed %v, models %v, efforts %v", s.ChatAgentsAllowed, s.ChatModels, s.ChatEfforts)
	}
	if len(s.ChatAgents) != 4 || s.ChatAgents[0].Name != "acp:gemini-cli-2" {
		t.Fatalf("after remove: %+v", s.ChatAgents)
	}
}
