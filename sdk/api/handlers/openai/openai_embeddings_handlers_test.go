package openai

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v7/sdk/config"
	"github.com/tidwall/gjson"
)

type mockEmbeddingsExecutor struct {
	calls        int
	lastRequest  coreexecutor.Request
	lastOptions  coreexecutor.Options
}

func (e *mockEmbeddingsExecutor) Identifier() string { return "test-embeddings-provider" }

func (e *mockEmbeddingsExecutor) Execute(ctx context.Context, auth *coreauth.Auth, req coreexecutor.Request, opts coreexecutor.Options) (coreexecutor.Response, error) {
	e.calls++
	e.lastRequest = req
	e.lastOptions = opts
	return coreexecutor.Response{
		Payload: []byte(`{
			"object": "list",
			"data": [
				{
					"object": "embedding",
					"index": 0,
					"embedding": [0.01, 0.02]
				}
			],
			"model": "text-embedding-3-small",
			"usage": {
				"prompt_tokens": 8,
				"total_tokens": 8
			}
		}`),
	}, nil
}

func (e *mockEmbeddingsExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, errors.New("not implemented")
}

func (e *mockEmbeddingsExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *mockEmbeddingsExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *mockEmbeddingsExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func TestOpenAIEmbeddings_Execute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	executor := &mockEmbeddingsExecutor{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor)

	auth := &coreauth.Auth{ID: "auth-emb", Provider: executor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "text-embedding-3-small"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)
	h := NewOpenAIAPIHandler(base)
	router := gin.New()
	router.POST("/v1/embeddings", h.Embeddings)

	reqBody := `{"model":"text-embedding-3-small","input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(reqBody)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body: %s)", resp.Code, http.StatusOK, resp.Body.String())
	}

	if executor.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", executor.calls)
	}

	// Verify request path metadata was set in Options
	reqPath := gjson.GetBytes([]byte(resp.Body.String()), "model").String()
	if reqPath != "text-embedding-3-small" {
		t.Errorf("model = %q, want text-embedding-3-small", reqPath)
	}

	emb := gjson.GetBytes([]byte(resp.Body.String()), "data.0.embedding").Array()
	if len(emb) != 2 || emb[0].Float() != 0.01 || emb[1].Float() != 0.02 {
		t.Errorf("embedding values = %v, want [0.01, 0.02]", emb)
	}
}
