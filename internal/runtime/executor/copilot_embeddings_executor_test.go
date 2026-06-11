package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/auth/copilot"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

func TestIsCopilotEmbeddingsRequest(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{
			name: "exact embeddings path",
			path: "/v1/embeddings",
			want: true,
		},
		{
			name: "embeddings path in route",
			path: "/openai/v1/embeddings",
			want: true,
		},
		{
			name: "unrelated path",
			path: "/v1/chat/completions",
			want: false,
		},
		{
			name: "empty path",
			path: "",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := cliproxyexecutor.Options{
				Metadata: map[string]any{
					"request_path": tt.path,
				},
			}
			if got := isCopilotEmbeddingsRequest(opts); got != tt.want {
				t.Errorf("isCopilotEmbeddingsRequest() = %v, want %v for path %q", got, tt.want, tt.path)
			}
		})
	}
}

func TestCopilotExecutor_Embeddings_Unauthorized(t *testing.T) {
	exec := NewCopilotExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		Metadata: map[string]any{},
	}
	req := cliproxyexecutor.Request{
		Model:   "text-embedding-3-small",
		Payload: []byte(`{"input":"hello","model":"text-embedding-3-small"}`),
	}
	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			"request_path": "/v1/embeddings",
		},
	}

	_, err := exec.Execute(context.Background(), auth, req, opts)
	if err == nil {
		t.Fatalf("expected error due to missing github token, got nil")
	}
	if err.Error() != "copilot: github access token is unavailable for embeddings" {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestCopilotExecutor_Embeddings_Success(t *testing.T) {
	var receivedAuthHeader string
	var receivedAPIVersion string
	var receivedBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuthHeader = r.Header.Get("Authorization")
		receivedAPIVersion = r.Header.Get("X-GitHub-Api-Version")
		var err error
		receivedBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("failed to read upstream body: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
            "model": "text-embedding-3-small-512",
            "data": [
                {
                    "index": 0,
                    "embedding": [0.1, 0.2, 0.3]
                }
            ],
            "usage": {
                "prompt_tokens": 10,
                "total_tokens": 10
            }
        }`))
	}))
	defer server.Close()

	copilot.SetEmbeddingsURLForTest(server.URL)
	defer copilot.SetEmbeddingsURLForTest("https://api.github.com/embeddings")

	cfg := &config.Config{}
	exec := NewCopilotExecutor(cfg)

	auth := &cliproxyauth.Auth{
		ID:       "test-auth-id",
		Provider: "copilot",
		Metadata: map[string]any{
			"github_access_token": "gho_test_token_123",
		},
	}

	req := cliproxyexecutor.Request{
		Model:   "text-embedding-3-small-512",
		Payload: []byte(`{"input":"hello","model":"text-embedding-3-small-512"}`),
	}
	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			"request_path": "/v1/embeddings",
		},
	}

	resp, err := exec.Execute(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("Execute() unexpected error: %v", err)
	}

	// Verify headers and upstream payload
	if receivedAuthHeader != "Bearer gho_test_token_123" {
		t.Errorf("Authorization header = %q, want Bearer gho_test_token_123", receivedAuthHeader)
	}
	if receivedAPIVersion != "2026-01-09" {
		t.Errorf("X-GitHub-Api-Version = %q, want 2026-01-09", receivedAPIVersion)
	}

	upstreamModel := gjson.GetBytes(receivedBody, "embedding_model").String()
	if upstreamModel != "text-embedding-3-small-512" {
		t.Errorf("upstream embedding_model = %q, want text-embedding-3-small-512", upstreamModel)
	}

	inputs := gjson.GetBytes(receivedBody, "inputs").Array()
	if len(inputs) != 1 || inputs[0].String() != "hello" {
		t.Errorf("upstream inputs = %v, want ['hello']", inputs)
	}

	// Verify downstream translated response
	root := gjson.ParseBytes(resp.Payload)
	if root.Get("object").String() != "list" {
		t.Errorf("object = %q, want list", root.Get("object").String())
	}
	if root.Get("model").String() != "text-embedding-3-small-512" {
		t.Errorf("model = %q, want text-embedding-3-small-512", root.Get("model").String())
	}

	emb := root.Get("data.0.embedding").Array()
	if len(emb) != 3 || emb[0].Float() != 0.1 || emb[1].Float() != 0.2 || emb[2].Float() != 0.3 {
		t.Errorf("embedding values = %v, want [0.1, 0.2, 0.3]", emb)
	}
}

func TestRemoveUnsupportedCopilotTools(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name: "strip image_generation from tools",
			input: `{
                "model": "gpt-5.3-codex",
                "tools": [
                    {"type": "image_generation", "output_format": "png"},
                    {"type": "function", "function": {"name": "get_weather"}}
                ]
            }`,
			expected: `{
                "model": "gpt-5.3-codex",
                "tools": [
                    {"type": "function", "function": {"name": "get_weather"}}
                ]
            }`,
		},
		{
			name: "strip image_generation string tool_choice",
			input: `{
                "model": "gpt-5.3-codex",
                "tools": [{"type": "image_generation"}],
                "tool_choice": "image_generation"
            }`,
			expected: `{
                "model": "gpt-5.3-codex",
                "tools": []
            }`,
		},
		{
			name: "strip image_generation object tool_choice",
			input: `{
                "model": "gpt-5.3-codex",
                "tools": [{"type": "image_generation"}],
                "tool_choice": {"type": "image_generation"}
            }`,
			expected: `{
                "model": "gpt-5.3-codex",
                "tools": []
            }`,
		},
		{
			name: "strip image_generation tool_choice with type tool",
			input: `{
                "model": "gpt-5.3-codex",
                "tools": [{"type": "image_generation"}],
                "tool_choice": {"type": "tool", "name": "image_generation"}
            }`,
			expected: `{
                "model": "gpt-5.3-codex",
                "tools": []
            }`,
		},
		{
			name: "keep other tool_choice untouched",
			input: `{
                "model": "gpt-5.3-codex",
                "tool_choice": "auto"
            }`,
			expected: `{
                "model": "gpt-5.3-codex",
                "tool_choice": "auto"
            }`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := removeUnsupportedCopilotTools([]byte(tt.input))

			// Compact both got and expected to compare easily
			var gotMap, expectedMap map[string]any
			if err := json.Unmarshal(got, &gotMap); err != nil {
				t.Fatalf("failed to unmarshal got: %v", err)
			}
			if err := json.Unmarshal([]byte(tt.expected), &expectedMap); err != nil {
				t.Fatalf("failed to unmarshal expected: %v", err)
			}

			gotCompact, _ := json.Marshal(gotMap)
			expectedCompact, _ := json.Marshal(expectedMap)

			if string(gotCompact) != string(expectedCompact) {
				t.Errorf("removeUnsupportedCopilotTools() = %s, want %s", string(gotCompact), string(expectedCompact))
			}
		})
	}
}

func TestCopilotExecutor_CacheUnsupportedTools(t *testing.T) {
	// Clear the global cache before starting the test
	copilotDisabledTools.Range(func(key, _ any) bool {
		copilotDisabledTools.Delete(key)
		return true
	})

	var receivedBody []byte
	var callCount int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("failed to read body: %v", err)
		}
		receivedBody = body

		if callCount == 1 {
			// First call fails with the unsupported tool error
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"The requested tool image_generation is not supported.","code":"unsupported_value","param":"tools","type":"invalid_request_error"}}`))
		} else {
			// Subsequent calls succeed since the tool gets stripped
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"success"}}]}`))
		}
	}))
	defer server.Close()

	cfg := &config.Config{
		AuthDir: t.TempDir(),
	}
	exec := NewCopilotExecutor(cfg)

	auth := &cliproxyauth.Auth{
		ID:       "test-auth-id",
		Provider: "copilot",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": server.URL,
		},
	}

	req := cliproxyexecutor.Request{
		Model:   "gpt-5.3-codex",
		Payload: []byte(`{"model":"gpt-5.3-codex","tools":[{"type":"image_generation"}]}`),
	}

	// 1. First execution: should automatically retry and succeed!
	resp, err := exec.Execute(context.Background(), auth, req, cliproxyexecutor.Options{})
	if err != nil {
		t.Fatalf("expected execution to succeed, got error: %v", err)
	}

	// Verify that the model was stored in the cache
	if _, cached := copilotDisabledTools.Load("gpt-5.3-codex"); !cached {
		t.Fatalf("expected gpt-5.3-codex to be stored in copilotDisabledTools cache")
	}

	// Verify that "image_generation" was stripped from the upstream request body
	tools := gjson.GetBytes(receivedBody, "tools").Array()
	if len(tools) != 0 {
		t.Errorf("expected tools array to be empty, got: %s", string(receivedBody))
	}

	// Verify the downstream response
	content := gjson.GetBytes(resp.Payload, "choices.0.message.content").String()
	if content != "success" {
		t.Errorf("content = %q, want success", content)
	}
}

func TestNormalizeCopilotToolCallArguments(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name: "empty arguments string normalized to empty object",
			input: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": ""
                                }
                            }
                        ]
                    }
                ]
            }`,
			expected: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": "{}"
                                }
                            }
                        ]
                    }
                ]
            }`,
		},
		{
			name: "invalid json arguments string normalized to empty object",
			input: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": "invalid-json"
                                }
                            }
                        ]
                    }
                ]
            }`,
			expected: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": "{}"
                                }
                            }
                        ]
                    }
                ]
            }`,
		},
		{
			name: "valid json arguments string untouched",
			input: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": "{\"param\":\"value\"}"
                                }
                            }
                        ]
                    }
                ]
            }`,
			expected: `{
                "messages": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {
                                "id": "call_123",
                                "type": "function",
                                "function": {
                                    "name": "test_tool",
                                    "arguments": "{\"param\":\"value\"}"
                                }
                            }
                        ]
                    }
                ]
            }`,
		},
		{
			name: "responses input empty arguments normalized to empty object",
			input: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": ""
                    }
                ]
            }`,
			expected: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "{}"
                    }
                ]
            }`,
		},
		{
			name: "responses input invalid json arguments normalized to empty object",
			input: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "invalid-json"
                    }
                ]
            }`,
			expected: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "{}"
                    }
                ]
            }`,
		},
		{
			name: "responses input missing arguments normalized to empty object",
			input: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool"
                    }
                ]
            }`,
			expected: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "{}"
                    }
                ]
            }`,
		},
		{
			name: "responses input valid json arguments untouched",
			input: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "{\"param\":\"value\"}"
                    }
                ]
            }`,
			expected: `{
                "input": [
                    {
                        "type": "function_call",
                        "call_id": "call_123",
                        "name": "test_tool",
                        "arguments": "{\"param\":\"value\"}"
                    }
                ]
            }`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeCopilotToolCallArguments([]byte(tt.input))

			var gotMap, expectedMap map[string]any
			if err := json.Unmarshal(got, &gotMap); err != nil {
				t.Fatalf("failed to unmarshal got: %v", err)
			}
			if err := json.Unmarshal([]byte(tt.expected), &expectedMap); err != nil {
				t.Fatalf("failed to unmarshal expected: %v", err)
			}

			gotCompact, _ := json.Marshal(gotMap)
			expectedCompact, _ := json.Marshal(expectedMap)

			if string(gotCompact) != string(expectedCompact) {
				t.Errorf("normalizeCopilotToolCallArguments() = %s, want %s", string(gotCompact), string(expectedCompact))
			}
		})
	}
}
