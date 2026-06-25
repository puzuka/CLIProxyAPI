package claude

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestDebugMiMoTranslation(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name: "simple",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"system": "You are a helpful assistant.",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				]
			}`,
		},
		{
			name: "thinking_only_assistant",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"system": "You are a helpful assistant.",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]},
					{"role": "assistant", "content": [
						{"type": "thinking", "thinking": "Let me think..."}
					]},
					{"role": "user", "content": [{"type": "text", "text": "How are you?"}]}
				]
			}`,
		},
		{
			name: "tool_use_and_result",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"system": "You are a helpful assistant.",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]},
					{"role": "assistant", "content": [
						{"type": "tool_use", "id": "call_1", "name": "test", "input": {"arg": "value"}}
					]},
					{"role": "user", "content": [
						{"type": "tool_result", "tool_use_id": "call_1", "content": "result"}
					]}
				]
			}`,
		},
		{
			name: "redacted_thinking",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]},
					{"role": "assistant", "content": [
						{"type": "redacted_thinking", "data": "secret"},
						{"type": "text", "text": "Hi!"}
					]},
					{"role": "user", "content": [{"type": "text", "text": "How are you?"}]}
				]
			}`,
		},
		{
			name: "empty_text_blocks",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": ""}]},
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				]
			}`,
		},
		{
			name: "system_thinking",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 1024,
				"system": [
					{"type": "thinking", "thinking": "system thinking"},
					{"type": "text", "text": "System prompt."}
				],
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				]
			}`,
		},
		{
			name: "multiturn_realistic",
			input: `{
				"model": "mimo-v2.5-pro",
				"stream": true,
				"max_tokens": 16000,
				"system": "You are Claude Code.",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello, tell me a joke"}]},
					{"role": "assistant", "content": [
						{"type": "thinking", "thinking": "The user wants a joke. Let me think of a good one."},
						{"type": "text", "text": "Why did the chicken cross the road? To get to the other side!"}
					]},
					{"role": "user", "content": [{"type": "text", "text": "Tell me another one"}]},
					{"role": "assistant", "content": [
						{"type": "thinking", "thinking": "Another joke request. Let me think..."},
						{"type": "redacted_thinking", "data": "some redacted content"},
						{"type": "text", "text": "Why don't scientists trust atoms? Because they make up everything!"}
					]},
					{"role": "user", "content": [{"type": "text", "text": "One more please"}]}
				]
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ConvertClaudeRequestToOpenAI("mimo-v2.5-pro", []byte(tt.input), true)
			var prettyJSON map[string]interface{}
			if err := json.Unmarshal(result, &prettyJSON); err != nil {
				t.Fatalf("invalid JSON output: %v\nRaw: %s", err, string(result))
			}
			pretty, _ := json.MarshalIndent(prettyJSON, "", "  ")
			fmt.Printf("=== %s ===\n%s\n\n", tt.name, string(pretty))
		})
	}
}
