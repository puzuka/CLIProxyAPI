package claude

import (
	"context"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestEmptyBlockCasesVerification(t *testing.T) {
	ctx := context.Background()
	originalRequest := []byte(`{"messages":[]}`)

	t.Run("nonstream empty output", func(t *testing.T) {
		payload := []byte(`{"type":"response.completed","response":{"id":"r1","model":"grok","usage":{"input_tokens":1,"output_tokens":0},"output":[]}}`)
		out := ConvertCodexResponseToClaudeNonStream(ctx, "", originalRequest, nil, payload, nil)
		t.Logf("nonstream empty output => %s", string(out))
		if len(gjson.GetBytes(out, "content").Array()) == 0 {
			t.Fatal("expected content blocks")
		}
		if got := gjson.GetBytes(out, "content.0.text").String(); got != " " {
			t.Fatalf("fallback text = %q, want single space", got)
		}
	})

	t.Run("nonstream reasoning only", func(t *testing.T) {
		payload := []byte(`{"type":"response.completed","response":{"id":"r2","model":"grok","usage":{"input_tokens":1,"output_tokens":1},"output":[{"type":"reasoning","summary":[]}]}}`)
		out := ConvertCodexResponseToClaudeNonStream(ctx, "", originalRequest, nil, payload, nil)
		t.Logf("nonstream reasoning only => %s", string(out))
		if len(gjson.GetBytes(out, "content").Array()) == 0 {
			t.Fatal("expected content blocks")
		}
	})

	t.Run("nonstream message empty text", func(t *testing.T) {
		payload := []byte(`{"type":"response.completed","response":{"id":"r3","model":"grok","usage":{"input_tokens":1,"output_tokens":0},"output":[{"type":"message","content":[{"type":"output_text","text":""}]}]}}`)
		out := ConvertCodexResponseToClaudeNonStream(ctx, "", originalRequest, nil, payload, nil)
		t.Logf("nonstream message empty text => %s", string(out))
		if len(gjson.GetBytes(out, "content").Array()) == 0 {
			t.Fatal("expected content blocks")
		}
	})

	t.Run("stream completed only", func(t *testing.T) {
		var param any
		chunks := [][]byte{
			[]byte(`data: {"type":"response.created","response":{"id":"r4","model":"grok"}}`),
			[]byte(`data: {"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":0}}}`),
		}
		if !streamHasTextBlockForVerification(t, ctx, originalRequest, chunks, &param) {
			t.Fatal("expected stream text block")
		}
	})

	t.Run("nonstream reasoning with summary", func(t *testing.T) {
		payload := []byte(`{"type":"response.completed","response":{"id":"r6","model":"grok","usage":{"input_tokens":1,"output_tokens":1},"output":[{"type":"reasoning","encrypted_content":"enc","summary":[{"type":"summary_text","text":"thinking"}]}]}}`)
		out := ConvertCodexResponseToClaudeNonStream(ctx, "", originalRequest, nil, payload, nil)
		t.Logf("nonstream reasoning with summary => %s", string(out))
		content := gjson.GetBytes(out, "content")
		if len(content.Array()) < 2 {
			t.Fatalf("expected thinking + text blocks, got %s", string(out))
		}
		if got := content.Array()[1].Get("type").String(); got != "text" {
			t.Fatalf("second block type = %q, want text", got)
		}
		if got := content.Array()[1].Get("text").String(); got != " " {
			t.Fatalf("fallback text = %q, want single space", got)
		}
	})

	t.Run("stream output_item.done empty message", func(t *testing.T) {
		var param any
		chunks := [][]byte{
			[]byte(`data: {"type":"response.created","response":{"id":"r5","model":"grok"}}`),
			[]byte(`data: {"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":""}]}}`),
			[]byte(`data: {"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":0}}}`),
		}
		if !streamHasTextBlockForVerification(t, ctx, originalRequest, chunks, &param) {
			t.Fatal("expected stream text block")
		}
	})
}

func streamHasTextBlockForVerification(t *testing.T, ctx context.Context, originalRequest []byte, chunks [][]byte, param *any) bool {
	t.Helper()
	var outputs [][]byte
	for _, chunk := range chunks {
		outputs = append(outputs, ConvertCodexResponseToClaude(ctx, "", originalRequest, nil, chunk, param)...)
	}
	for _, out := range outputs {
		for _, line := range strings.Split(string(out), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := gjson.Parse(strings.TrimPrefix(line, "data: "))
			if data.Get("type").String() == "content_block_start" && data.Get("content_block.type").String() == "text" {
				t.Logf("stream text block found in chunk: %s", string(out))
				return true
			}
		}
	}
	t.Logf("stream outputs: %v", outputs)
	return false
}
