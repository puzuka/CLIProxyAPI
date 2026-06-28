package visionmw

import "testing"

func TestParseVisionMode(t *testing.T) {
	cases := []struct {
		in   string
		want visionMode
	}{
		{"", modeCustom},
		{"custom", modeCustom},
		{"CUSTOM", modeCustom},
		{"  Custom  ", modeCustom},
		{"DEFAULT_MODEL", modeDefaultModel},
		{"default", modeDefaultModel},
		{"INCLUDE_MODEL", modeIncludeModel},
		{"include", modeIncludeModel},
		{"bogus", modeCustom}, // unknown falls back to CUSTOM
	}
	for _, c := range cases {
		if got := parseVisionMode(c.in); got != c.want {
			t.Errorf("parseVisionMode(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestParseModelSet(t *testing.T) {
	set := parseModelSet("Deepseek-V4-Pro, kimi-k2.6 ,,  ")
	if len(set) != 2 {
		t.Fatalf("expected 2 entries, got %d: %v", len(set), set)
	}
	if !set["deepseek-v4-pro"] {
		t.Errorf("expected case-insensitive match for deepseek-v4-pro")
	}
	if !set["kimi-k2.6"] {
		t.Errorf("expected kimi-k2.6 to be present")
	}
	if set[""] {
		t.Errorf("empty entries must be dropped")
	}
}
