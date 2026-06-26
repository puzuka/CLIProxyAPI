package openai

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestStripToolChoiceWithoutTools_RemovesWhenToolsEmpty(t *testing.T) {
	input := []byte(`{"model":"gpt-5.5","tools":[],"tool_choice":"auto","input":"hello"}`)
	out := stripToolChoiceWithoutTools(input)

	if gjson.GetBytes(out, "tool_choice").Exists() {
		t.Fatalf("tool_choice should be removed, got %s", string(out))
	}
	if got := gjson.GetBytes(out, "tools").Raw; got != `[]` {
		t.Fatalf("tools = %s, want []", got)
	}
}

func TestStripToolChoiceWithoutTools_RemovesWhenToolsMissing(t *testing.T) {
	input := []byte(`{"model":"gpt-5.5","tool_choice":"auto","input":"hello"}`)
	out := stripToolChoiceWithoutTools(input)

	if gjson.GetBytes(out, "tool_choice").Exists() {
		t.Fatalf("tool_choice should be removed when tools missing, got %s", string(out))
	}
}

func TestStripToolChoiceWithoutTools_KeepsWhenToolsPresent(t *testing.T) {
	input := []byte(`{"model":"gpt-5.5","tools":[{"type":"function","name":"shell"}],"tool_choice":"auto"}`)
	out := stripToolChoiceWithoutTools(input)

	if got := gjson.GetBytes(out, "tool_choice").String(); got != "auto" {
		t.Fatalf("tool_choice = %q, want auto", got)
	}
}

func TestStripToolChoiceWithoutTools_NoOpWithoutToolChoice(t *testing.T) {
	input := []byte(`{"model":"gpt-5.5","tools":[],"input":"hello"}`)
	out := stripToolChoiceWithoutTools(input)

	if string(out) != string(input) {
		t.Fatalf("payload changed unexpectedly: %s", string(out))
	}
}
