package claude

import (
	"encoding/json"
	"fmt"
	"testing"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
)

func TestThinkingInSystem(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name: "system_thinking_and_text",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				],
				"system": [
					{"type": "thinking", "thinking": "system thinking"},
					{"type": "text", "text": "System prompt."}
				]
			}`,
		},
		{
			name: "system_thinking_only",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				],
				"system": [
					{"type": "thinking", "thinking": "only thinking, no text"}
				]
			}`,
		},
		{
			name: "system_redacted_thinking_and_text",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				],
				"system": [
					{"type": "redacted_thinking", "data": "redacted"},
					{"type": "text", "text": "System prompt."}
				]
			}`,
		},
		{
			name: "user_thinking_in_messages",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"messages": [
					{"role": "user", "content": [
						{"type": "thinking", "thinking": "user thinking"},
						{"type": "text", "text": "Hello"}
					]}
				]
			}`,
		},
		{
			name: "empty_content_after_filtering",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"messages": [
					{"role": "user", "content": [
						{"type": "thinking", "thinking": "only thinking"},
						{"type": "redacted_thinking", "data": "redacted"}
					]}
				]
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from := sdktranslator.FromString("claude")
			to := sdktranslator.FromString("openai")
			result := sdktranslator.TranslateRequest(from, to, "mimo-v2.5-pro", []byte(tt.input), true)

			var prettyJSON map[string]interface{}
			if err := json.Unmarshal(result, &prettyJSON); err != nil {
				t.Fatalf("invalid JSON output: %v\nRaw: %s", err, string(result))
			}
			pretty, _ := json.MarshalIndent(prettyJSON, "", "  ")
			fmt.Printf("=== %s ===\n%s\n\n", tt.name, string(pretty))

			// Check for thinking blocks in the output
			msgs, ok := prettyJSON["messages"].([]interface{})
			if !ok {
				return
			}
			for i, msg := range msgs {
				msgMap, ok := msg.(map[string]interface{})
				if !ok {
					continue
				}
				content, ok := msgMap["content"].([]interface{})
				if !ok {
					continue
				}
				for j, part := range content {
					partMap, ok := part.(map[string]interface{})
					if !ok {
						continue
					}
					partType, _ := partMap["type"].(string)
					if partType == "thinking" || partType == "redacted_thinking" {
						t.Errorf("FOUND thinking block in output: messages[%d].content[%d] = %v", i, j, partMap)
					}
				}
			}

			// Check system message too
			system, ok := prettyJSON["system"]
			if ok {
				switch s := system.(type) {
				case []interface{}:
					for j, part := range s {
						partMap, ok := part.(map[string]interface{})
						if !ok {
							continue
						}
						partType, _ := partMap["type"].(string)
						if partType == "thinking" || partType == "redacted_thinking" {
							t.Errorf("FOUND thinking block in system[%d] = %v", j, partMap)
						}
					}
				}
			}
		})
	}
}
