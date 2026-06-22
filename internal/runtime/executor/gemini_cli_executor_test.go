package executor

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestNormalizeGeminiCLIMidConversationSystemMovesSystemContents(t *testing.T) {
	body := []byte(`{
		"request": {
			"systemInstruction": {
				"role": "user",
				"parts": [{"text": "top-level system"}]
			},
			"contents": [
				{"role": "user", "parts": [{"text": "hello"}]},
				{"role": "system", "parts": [{"text": "mid-session system"}]},
				{"role": "model", "parts": [{"text": "ok"}]}
			]
		}
	}`)

	out := normalizeGeminiCLIMidConversationSystem(body)

	if got := gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String(); got != "top-level system\n\nmid-session system" {
		t.Fatalf("system instruction = %q", got)
	}
	contents := gjson.GetBytes(out, "request.contents").Array()
	if len(contents) != 2 {
		t.Fatalf("contents length = %d, want 2: %s", len(contents), out)
	}
	if got := contents[0].Get("role").String(); got != "user" {
		t.Fatalf("first role = %q, want user", got)
	}
	if got := contents[1].Get("role").String(); got != "model" {
		t.Fatalf("second role = %q, want model", got)
	}
	if gjson.GetBytes(out, `request.contents.#(role=="system")`).Exists() {
		t.Fatalf("system content was not removed: %s", out)
	}
}

func TestNormalizeGeminiCLIMidConversationSystemCreatesInstruction(t *testing.T) {
	body := []byte(`{
		"request": {
			"contents": [
				{"role": "system", "parts": [{"text": "session context"}]},
				{"role": "user", "parts": [{"text": "hello"}]}
			]
		}
	}`)

	out := normalizeGeminiCLIMidConversationSystem(body)

	if got := gjson.GetBytes(out, "request.systemInstruction.role").String(); got != "user" {
		t.Fatalf("system instruction role = %q, want user", got)
	}
	if got := gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String(); got != "session context" {
		t.Fatalf("system instruction text = %q", got)
	}
	if got := gjson.GetBytes(out, "request.contents.0.role").String(); got != "user" {
		t.Fatalf("remaining role = %q, want user", got)
	}
}
