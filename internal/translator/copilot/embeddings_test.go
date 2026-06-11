package copilot

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"testing"

	"github.com/tidwall/gjson"
)

func TestTranslateEmbeddingsRequest_StringInput(t *testing.T) {
	in := []byte(`{"input":"hello world","model":"text-embedding-3-small"}`)
	out, err := TranslateEmbeddingsRequest(in, "text-embedding-3-small-512")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	root := gjson.ParseBytes(out)
	if got := root.Get("embedding_model").String(); got != "text-embedding-3-small-512" {
		t.Fatalf("embedding_model = %q, want text-embedding-3-small-512", got)
	}
	if got := root.Get("input_type").String(); got != "document" {
		t.Fatalf("input_type = %q, want document", got)
	}
	inputs := root.Get("inputs").Array()
	if len(inputs) != 1 || inputs[0].String() != "hello world" {
		t.Fatalf("inputs = %v, want [hello world]", inputs)
	}
}

func TestTranslateEmbeddingsRequest_ArrayInput(t *testing.T) {
	in := []byte(`{"input":["a","b","c"],"model":"text-embedding-3-small"}`)
	out, err := TranslateEmbeddingsRequest(in, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	root := gjson.ParseBytes(out)
	if got := root.Get("embedding_model").String(); got != "text-embedding-3-small" {
		t.Fatalf("embedding_model = %q, want text-embedding-3-small (fallback to body)", got)
	}
	inputs := root.Get("inputs").Array()
	if len(inputs) != 3 {
		t.Fatalf("inputs len = %d, want 3", len(inputs))
	}
}

func TestTranslateEmbeddingsRequest_CustomInputType(t *testing.T) {
	in := []byte(`{"input":"q","model":"m","input_type":"query"}`)
	out, err := TranslateEmbeddingsRequest(in, "m")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := gjson.GetBytes(out, "input_type").String(); got != "query" {
		t.Fatalf("input_type = %q, want query", got)
	}
}

func TestTranslateEmbeddingsRequest_Errors(t *testing.T) {
	cases := map[string][]byte{
		"missing input":      []byte(`{"model":"m"}`),
		"empty input string": []byte(`{"input":"   ","model":"m"}`),
		"empty input array":  []byte(`{"input":[],"model":"m"}`),
		"token array":        []byte(`{"input":[[1,2,3]],"model":"m"}`),
		"missing model":      []byte(`{"input":"hi"}`),
	}
	for name, body := range cases {
		if _, err := TranslateEmbeddingsRequest(body, ""); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}

func TestTranslateEmbeddingsResponse_Float(t *testing.T) {
	github := []byte(`{"model":"text-embedding-3-small","data":[{"index":0,"embedding":[0.1,0.2,0.3]}],"usage":{"prompt_tokens":5,"total_tokens":5}}`)
	out := TranslateEmbeddingsResponse("text-embedding-3-small", github, "float")
	root := gjson.ParseBytes(out)
	if got := root.Get("object").String(); got != "list" {
		t.Fatalf("object = %q, want list", got)
	}
	if got := root.Get("model").String(); got != "text-embedding-3-small" {
		t.Fatalf("model = %q", got)
	}
	data := root.Get("data").Array()
	if len(data) != 1 {
		t.Fatalf("data len = %d, want 1", len(data))
	}
	if got := data[0].Get("object").String(); got != "embedding" {
		t.Fatalf("data[0].object = %q, want embedding", got)
	}
	emb := data[0].Get("embedding").Array()
	if len(emb) != 3 || emb[0].Float() != 0.1 {
		t.Fatalf("embedding = %v", emb)
	}
	if got := root.Get("usage.total_tokens").Int(); got != 5 {
		t.Fatalf("usage.total_tokens = %d, want 5", got)
	}
}

func TestTranslateEmbeddingsResponse_Base64(t *testing.T) {
	github := []byte(`{"data":[{"index":0,"embedding":[0.5,-1.5]}]}`)
	out := TranslateEmbeddingsResponse("m", github, "base64")
	encoded := gjson.GetBytes(out, "data.0.embedding").String()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	if len(raw) != 8 {
		t.Fatalf("decoded len = %d, want 8", len(raw))
	}
	v0 := math.Float32frombits(binary.LittleEndian.Uint32(raw[0:4]))
	v1 := math.Float32frombits(binary.LittleEndian.Uint32(raw[4:8]))
	if v0 != 0.5 || v1 != -1.5 {
		t.Fatalf("decoded floats = %v,%v want 0.5,-1.5", v0, v1)
	}
	// Usage must be synthesized when absent.
	if !gjson.GetBytes(out, "usage").Exists() {
		t.Fatalf("usage block missing")
	}
}

func TestEncodingFormat(t *testing.T) {
	if got := EncodingFormat([]byte(`{"encoding_format":"base64"}`)); got != "base64" {
		t.Fatalf("got %q, want base64", got)
	}
	if got := EncodingFormat([]byte(`{}`)); got != "float" {
		t.Fatalf("got %q, want float", got)
	}
	if got := EncodingFormat([]byte(`{"encoding_format":"FLOAT"}`)); got != "float" {
		t.Fatalf("got %q, want float", got)
	}
}
