package claude

import (
	"encoding/json"
	"fmt"
	"testing"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
)

func TestFullPipelineMiMo(t *testing.T) {
	// Simulate a real Claude Code multi-turn conversation with tool use
	input := `{
		"model": "mimo-v2.5-pro",
		"stream": true,
		"max_tokens": 16000,
		"system": [
			{"type": "text", "text": "You are Claude Code, Anthropic's official CLI for Claude.", "cache_control": {"type": "ephemeral"}}
		],
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "What is 2+2?"}]},
			{"role": "assistant", "content": [
				{"type": "thinking", "thinking": "Simple math: 2+2=4"},
				{"type": "text", "text": "2+2 = 4"}
			]},
			{"role": "user", "content": [{"type": "text", "text": "Now use a tool to calculate 3+3"}]},
			{"role": "assistant", "content": [
				{"type": "thinking", "thinking": "I should use the calculator tool"},
				{"type": "tool_use", "id": "toolu_123", "name": "calculator", "input": {"expression": "3+3"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_123", "content": "6"}
			]},
			{"role": "assistant", "content": [
				{"type": "text", "text": "The calculator shows 3+3 = 6."}
			]},
			{"role": "user", "content": [{"type": "text", "text": "Thanks!"}]}
		]
	}`

	from := sdktranslator.FromString("claude")
	to := sdktranslator.FromString("openai")
	translated := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", []byte(input), true)

	var pretty map[string]interface{}
	json.Unmarshal(translated, &pretty)
	b, _ := json.MarshalIndent(pretty, "", "  ")
	fmt.Printf("=== Translated Output ===\n%s\n\n", string(b))

	// Check for malformed blocks
	found := checkMalformed(t, translated, "translated")
	if !found {
		t.Log("No malformed blocks found in translated output")
	}

	// Also test with tool_result that has array content (Claude Code pattern with images)
	input2 := `{
		"model": "mimo-v2.5-pro",
		"stream": true,
		"max_tokens": 16000,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Read this file"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_456", "name": "Read", "input": {"file_path": "/test.go"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_456", "content": [
					{"type": "text", "text": "package main\n\nfunc main() {}"},
					{"type": "text", "text": ""}
				]}
			]}
		]
	}`

	translated2 := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", []byte(input2), true)
	json.Unmarshal(translated2, &pretty)
	b, _ = json.MarshalIndent(pretty, "", "  ")
	fmt.Printf("=== Tool Result with Array Content ===\n%s\n\n", string(b))

	found = checkMalformed(t, translated2, "tool_result_array")
	if !found {
		t.Log("No malformed blocks found in tool_result_array output")
	}

	// Test with content block that has NO text field at all (edge case)
	input3 := `{
		"model": "mimo-v2.5-pro",
		"stream": true,
		"messages": [
			{"role": "user", "content": [
				{"type": "text", "text": "Hello"},
				{"type": "text"},
				{"type": "text", "text": "World"}
			]}
		]
	}`

	translated3 := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", []byte(input3), true)
	json.Unmarshal(translated3, &pretty)
	b, _ = json.MarshalIndent(pretty, "", "  ")
	fmt.Printf("=== Text Block Without Text Field ===\n%s\n\n", string(b))

	found = checkMalformed(t, translated3, "missing_text")
	if !found {
		t.Log("No malformed blocks found in missing_text output")
	}

	// Test: What does Claude Code send for tool results with images?
	input4 := `{
		"model": "mimo-v2.5-pro",
		"stream": true,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Look at this image"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_789", "name": "screenshot", "input": {}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_789", "content": [
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}},
					{"type": "text", "text": "Here is the screenshot"}
				]}
			]}
		]
	}`

	translated4 := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", []byte(input4), true)
	json.Unmarshal(translated4, &pretty)
	b, _ = json.MarshalIndent(pretty, "", "  ")
	fmt.Printf("=== Tool Result with Image ===\n%s\n\n", string(b))

	found = checkMalformed(t, translated4, "tool_result_image")
	if !found {
		t.Log("No malformed blocks found in tool_result_image output")
	}
}

func checkMalformed(t *testing.T, body []byte, label string) bool {
	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		t.Errorf("[%s] Invalid JSON: %v", label, err)
		return true
	}

	msgs, ok := data["messages"].([]interface{})
	if !ok {
		return false
	}

	found := false
	for i, msg := range msgs {
		msgMap, ok := msg.(map[string]interface{})
		if !ok {
			continue
		}

		content, ok := msgMap["content"]
		if !ok {
			continue
		}

		contentArr, ok := content.([]interface{})
		if !ok {
			continue
		}

		for j, part := range contentArr {
			partMap, ok := part.(map[string]interface{})
			if !ok {
				continue
			}

			partType, _ := partMap["type"].(string)
			if partType == "text" {
				if _, hasText := partMap["text"]; !hasText {
					t.Errorf("[%s] FOUND MALFORMED: messages[%d].content[%d] = %v", label, i, j, partMap)
					found = true
				}
			}
		}
	}

	return found
}
