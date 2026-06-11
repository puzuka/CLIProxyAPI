// Package copilot provides request/response translation between the
// OpenAI-compatible embeddings shape that proxy clients send to /v1/embeddings
// and the GitHub embeddings shape served by api.github.com.
//
// OpenAI request:  {"input": "..."|[...], "model": "...", "encoding_format": "float"|"base64", "dimensions": N}
// GitHub request:  {"inputs": [...], "input_type": "document", "embedding_model": "..."}
//
// The GitHub response is already close to OpenAI's embeddings response
// ({"data":[{"object":"embedding","index":0,"embedding":[...]}],"model":...,"usage":...}),
// so the response translation normalizes shape, honors the client's requested
// encoding_format, and guarantees a usage block is present.
package copilot

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// defaultInputType matches the value observed in captured VS Code Copilot
// embeddings traffic. OpenAI's embeddings API has no input_type field, so this
// is the default unless the client explicitly provides one.
const defaultInputType = "document"

// TranslateEmbeddingsRequest converts an OpenAI-compatible embeddings request
// body into the GitHub embeddings wire shape. model is the resolved (normalized,
// prefix-stripped) model that should be sent to GitHub as embedding_model.
func TranslateEmbeddingsRequest(openAIReq []byte, model string) ([]byte, error) {
	inputs, err := extractInputs(openAIReq)
	if err != nil {
		return nil, err
	}

	inputType := strings.TrimSpace(gjson.GetBytes(openAIReq, "input_type").String())
	if inputType == "" {
		inputType = defaultInputType
	}

	embeddingModel := strings.TrimSpace(model)
	if embeddingModel == "" {
		embeddingModel = strings.TrimSpace(gjson.GetBytes(openAIReq, "model").String())
	}
	if embeddingModel == "" {
		return nil, fmt.Errorf("copilot embeddings: model is required")
	}

	payload := map[string]any{
		"inputs":          inputs,
		"input_type":      inputType,
		"embedding_model": embeddingModel,
	}
	return json.Marshal(payload)
}

// extractInputs normalizes OpenAI's polymorphic "input" field (string or array
// of strings) into the array of strings GitHub expects. Token-array inputs
// (arrays of integers) are not supported by the GitHub surface and are rejected
// with a clear error rather than silently dropped.
func extractInputs(openAIReq []byte) ([]string, error) {
	input := gjson.GetBytes(openAIReq, "input")
	if !input.Exists() {
		return nil, fmt.Errorf("copilot embeddings: input is required")
	}

	if input.IsArray() {
		arr := input.Array()
		inputs := make([]string, 0, len(arr))
		for _, item := range arr {
			switch item.Type {
			case gjson.String:
				inputs = append(inputs, item.String())
			default:
				if item.IsArray() {
					return nil, fmt.Errorf("copilot embeddings: token-array input is not supported")
				}
				inputs = append(inputs, item.String())
			}
		}
		if len(inputs) == 0 {
			return nil, fmt.Errorf("copilot embeddings: input array is empty")
		}
		return inputs, nil
	}

	value := input.String()
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("copilot embeddings: input is empty")
	}
	return []string{value}, nil
}

// EncodingFormat returns the client-requested encoding_format, defaulting to
// "float". Only "float" and "base64" are meaningful for OpenAI clients.
func EncodingFormat(openAIReq []byte) string {
	format := strings.TrimSpace(strings.ToLower(gjson.GetBytes(openAIReq, "encoding_format").String()))
	if format == "base64" {
		return "base64"
	}
	return "float"
}

// TranslateEmbeddingsResponse converts a GitHub embeddings response into the
// OpenAI-compatible embeddings response. responseModel is echoed back to the
// client as the "model" field; encodingFormat controls whether each embedding
// is emitted as a raw float array ("float") or a base64-encoded little-endian
// float32 buffer ("base64"), matching OpenAI's encoding_format contract.
func TranslateEmbeddingsResponse(responseModel string, githubResp []byte, encodingFormat string) []byte {
	root := gjson.ParseBytes(githubResp)

	out := []byte(`{"object":"list","data":[]}`)

	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = strings.TrimSpace(root.Get("model").String())
	}
	out, _ = sjson.SetBytes(out, "model", model)

	index := 0
	root.Get("data").ForEach(func(_, item gjson.Result) bool {
		embedding := item.Get("embedding")
		if !embedding.Exists() {
			return true
		}
		idx := index
		if idxResult := item.Get("index"); idxResult.Exists() {
			idx = int(idxResult.Int())
		}
		base := fmt.Sprintf("data.%d", index)
		out, _ = sjson.SetBytes(out, base+".object", "embedding")
		out, _ = sjson.SetBytes(out, base+".index", idx)
		if encodingFormat == "base64" {
			out, _ = sjson.SetBytes(out, base+".embedding", floatsToBase64(embedding))
		} else {
			out, _ = sjson.SetRawBytes(out, base+".embedding", []byte(embedding.Raw))
		}
		index++
		return true
	})

	if usage := root.Get("usage"); usage.Exists() {
		out, _ = sjson.SetRawBytes(out, "usage", []byte(usage.Raw))
	} else {
		out, _ = sjson.SetRawBytes(out, "usage", []byte(`{"prompt_tokens":0,"total_tokens":0}`))
	}

	return out
}

// floatsToBase64 encodes a JSON array of numbers as a base64 string of
// little-endian float32 values, matching the OpenAI base64 embedding format the
// official SDKs decode client-side.
func floatsToBase64(embedding gjson.Result) string {
	values := embedding.Array()
	buf := make([]byte, 0, len(values)*4)
	tmp := make([]byte, 4)
	for _, v := range values {
		binary.LittleEndian.PutUint32(tmp, math.Float32bits(float32(v.Float())))
		buf = append(buf, tmp...)
	}
	return base64.StdEncoding.EncodeToString(buf)
}
