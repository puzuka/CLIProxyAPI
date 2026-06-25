package claude

import (
	"testing"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
)

func TestTranslatorRegistration(t *testing.T) {
	from := sdktranslator.FromString("claude")
	to := sdktranslator.FromString("openai")

	// Check if the translator is registered
	hasRequest := sdktranslator.HasResponseTransformer(from, to)
	t.Logf("HasResponseTransformer(Claude→OpenAI) = %v", hasRequest)

	// Try a simple translation
	input := []byte(`{
		"model": "mimo-v2.5-pro",
		"stream": true,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
		]
	}`)

	result := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", input, true)
	if string(result) == string(input) {
		t.Error("TranslateRequest returned unchanged input - translator NOT registered!")
	} else {
		t.Log("TranslateRequest returned translated output - translator IS registered")
		t.Logf("Output: %s", string(result))
	}

	// Test with an unregistered format to see fallback
	unknownFrom := sdktranslator.FromString("unknown-format")
	result2 := sdktranslator.TranslateRequest(unknownFrom, to, "mimo-v2.5-pro", input, true)
	if string(result2) == string(input) {
		t.Log("Unknown format correctly falls back to original input")
	}
}
