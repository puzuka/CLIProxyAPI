package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/auth/copilot"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CopilotExecutor adapts GitHub Copilot OAuth credentials to the OpenAI-compatible API.
type CopilotExecutor struct {
	cfg    *config.Config
	compat *OpenAICompatExecutor
}

// NewCopilotExecutor creates an executor for GitHub Copilot.
func NewCopilotExecutor(cfg *config.Config) *CopilotExecutor {
	e := &CopilotExecutor{
		cfg:    cfg,
		compat: NewOpenAICompatExecutor(copilot.ProviderKey, cfg),
	}
	e.loadDisabledTools()
	return e
}

func (e *CopilotExecutor) Identifier() string {
	return copilot.ProviderKey
}

// copilotDisabledTools maps "model_name" (lowercase) -> true if image_generation is not supported.
var copilotDisabledTools sync.Map

func (e *CopilotExecutor) disabledToolsFilePath() string {
	authDir := ""
	if e.cfg != nil {
		authDir = e.cfg.AuthDir
	}
	resolved, err := util.ResolveAuthDir(authDir)
	if err != nil {
		resolved = filepath.Clean(os.Getenv("HOME") + "/.cli-proxy-api")
	}
	return filepath.Join(resolved, "copilot_disabled_tools.json")
}

func (e *CopilotExecutor) loadDisabledTools() {
	path := e.disabledToolsFilePath()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		log.Errorf("copilot: failed to unmarshal disabled tools: %v", err)
		return
	}
	for _, m := range list {
		copilotDisabledTools.Store(strings.ToLower(m), true)
	}
}

func (e *CopilotExecutor) saveDisabledTools() {
	path := e.disabledToolsFilePath()
	dir := filepath.Dir(path)
	_ = os.MkdirAll(dir, 0755)

	var list []string
	copilotDisabledTools.Range(func(key, value any) bool {
		if k, ok := key.(string); ok {
			list = append(list, k)
		}
		return true
	})

	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		log.Errorf("copilot: failed to marshal disabled tools: %v", err)
		return
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		log.Errorf("copilot: failed to write disabled tools cache: %v", err)
	}
}

func (e *CopilotExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if isCopilotEmbeddingsRequest(opts) {
		return e.executeEmbeddings(ctx, auth, req, opts)
	}

	modelName := strings.ToLower(strings.TrimSpace(req.Model))
	if _, disabled := copilotDisabledTools.Load(modelName); disabled {
		req.Payload = removeUnsupportedCopilotTools(req.Payload)
	}
	req.Payload = normalizeCopilotToolCallArguments(req.Payload)

	resp, err := e.compat.Execute(ctx, normalizeCopilotAuth(auth), req, opts)
	if err != nil {
		if strings.Contains(err.Error(), "image_generation is not supported") {
			copilotDisabledTools.Store(modelName, true)
			e.saveDisabledTools()
			// Retry immediately!
			req.Payload = removeUnsupportedCopilotTools(req.Payload)
			return e.compat.Execute(ctx, normalizeCopilotAuth(auth), req, opts)
		}
	}
	return resp, err
}

func (e *CopilotExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	modelName := strings.ToLower(strings.TrimSpace(req.Model))
	if _, disabled := copilotDisabledTools.Load(modelName); disabled {
		req.Payload = removeUnsupportedCopilotTools(req.Payload)
	}
	req.Payload = normalizeCopilotToolCallArguments(req.Payload)

	streamRes, err := e.compat.ExecuteStream(ctx, normalizeCopilotAuth(auth), req, opts)
	if err != nil {
		if strings.Contains(err.Error(), "image_generation is not supported") {
			copilotDisabledTools.Store(modelName, true)
			e.saveDisabledTools()
			// Retry immediately!
			req.Payload = removeUnsupportedCopilotTools(req.Payload)
			return e.compat.ExecuteStream(ctx, normalizeCopilotAuth(auth), req, opts)
		}
	}
	return streamRes, err
}

func removeUnsupportedCopilotTools(payload []byte) []byte {
	if len(payload) == 0 {
		return payload
	}
	// Check if "tools" exists
	tools := gjson.GetBytes(payload, "tools")
	if tools.Exists() && tools.IsArray() {
		filtered := []byte(`[]`)
		changed := false
		for _, tool := range tools.Array() {
			toolType := tool.Get("type").String()
			if toolType == "image_generation" {
				changed = true
				continue
			}
			updated, errSet := sjson.SetRawBytes(filtered, "-1", []byte(tool.Raw))
			if errSet == nil {
				filtered = updated
			}
		}
		if changed {
			updated, errSet := sjson.SetRawBytes(payload, "tools", filtered)
			if errSet == nil {
				payload = updated
			}
		}
	}

	// Check if "tool_choice" exists and needs to be cleaned up
	toolChoice := gjson.GetBytes(payload, "tool_choice")
	if toolChoice.Exists() {
		shouldRemove := false
		if toolChoice.Type == gjson.String {
			if toolChoice.String() == "image_generation" {
				shouldRemove = true
			}
		} else if toolChoice.Type == gjson.JSON {
			choiceType := toolChoice.Get("type").String()
			if choiceType == "image_generation" {
				shouldRemove = true
			} else if choiceType == "tool" && toolChoice.Get("name").String() == "image_generation" {
				shouldRemove = true
			}
		}
		if shouldRemove {
			updated, errDel := sjson.DeleteBytes(payload, "tool_choice")
			if errDel == nil {
				payload = updated
			}
		}
	}

	return payload
}

func (e *CopilotExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return e.compat.CountTokens(ctx, normalizeCopilotAuth(auth), req, opts)
}

func (e *CopilotExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	return e.compat.HttpRequest(ctx, normalizeCopilotAuth(auth), req)
}

func (e *CopilotExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if refreshed, handled, err := helps.RefreshAuthViaHome(ctx, e.cfg, auth); handled {
		return refreshed, err
	}
	if auth == nil {
		return nil, nil
	}
	githubToken := metadataString(auth.Metadata, "github_access_token")
	if githubToken == "" {
		return auth, nil
	}
	authSvc := copilot.NewCopilotAuthWithProxyURL(e.cfg, auth.ProxyURL)
	info, err := authSvc.RefreshCopilotToken(ctx, githubToken)
	if err != nil {
		return auth, err
	}

	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	now := time.Now().UTC()
	updated.Metadata["access_token"] = info.Token
	updated.Metadata["copilot_token"] = info.Token
	updated.Metadata["copilot_api_endpoint"] = info.APIEndpoint()
	updated.Metadata["copilot_token_expires_at"] = info.ExpiresAt
	updated.Metadata["copilot_token_refresh_in"] = info.RefreshIn
	updated.Metadata["headers"] = copilotHeadersAsAny()
	updated.Metadata["last_refresh"] = now.Format(time.RFC3339)
	if info.ExpiresAt > 0 {
		updated.Metadata["expired"] = time.Unix(info.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	updated.LastRefreshedAt = now
	return normalizeCopilotAuth(updated), nil
}

// ShouldPrepareRequestAuth returns true when the Copilot token is missing or
// within the refresh-lead window of expiry. This triggers a pre-request token
// exchange so the first call never fails due to a missing or stale token.
func (e *CopilotExecutor) ShouldPrepareRequestAuth(auth *cliproxyauth.Auth) bool {
	if auth == nil || auth.Metadata == nil {
		return false
	}
	githubToken := metadataString(auth.Metadata, "github_access_token")
	if githubToken == "" {
		return false
	}
	copilotToken := metadataString(auth.Metadata, "copilot_token")
	if copilotToken == "" {
		return true
	}
	expiresAt := metadataInt64(auth.Metadata, "copilot_token_expires_at")
	if expiresAt > 0 && time.Until(time.Unix(expiresAt, 0)) < 5*time.Minute {
		return true
	}
	return false
}

// PrepareRequestAuth exchanges the GitHub token for a fresh Copilot token and
// returns the updated auth with cached credentials for subsequent requests.
func (e *CopilotExecutor) PrepareRequestAuth(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	githubToken := metadataString(auth.Metadata, "github_access_token")
	if githubToken == "" {
		return auth, nil
	}
	authSvc := copilot.NewCopilotAuthWithProxyURL(e.cfg, auth.ProxyURL)
	info, err := authSvc.RefreshCopilotToken(ctx, githubToken)
	if err != nil {
		return auth, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	now := time.Now().UTC()
	updated.Metadata["access_token"] = info.Token
	updated.Metadata["copilot_token"] = info.Token
	updated.Metadata["copilot_api_endpoint"] = info.APIEndpoint()
	updated.Metadata["copilot_token_expires_at"] = info.ExpiresAt
	updated.Metadata["copilot_token_refresh_in"] = info.RefreshIn
	updated.Metadata["headers"] = copilotHeadersAsAny()
	updated.Metadata["last_refresh"] = now.Format(time.RFC3339)
	if info.ExpiresAt > 0 {
		updated.Metadata["expired"] = time.Unix(info.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	updated.LastRefreshedAt = now
	return normalizeCopilotAuth(updated), nil
}

func normalizeCopilotAuth(auth *cliproxyauth.Auth) *cliproxyauth.Auth {
	if auth == nil {
		return nil
	}
	out := auth.Clone()
	if out.Attributes == nil {
		out.Attributes = make(map[string]string)
	}
	out.Attributes["auth_kind"] = "oauth"
	token := metadataString(out.Metadata, "access_token")
	if token == "" {
		token = metadataString(out.Metadata, "copilot_token")
	}
	if token != "" {
		out.Attributes["api_key"] = token
	}
	baseURL := metadataString(out.Metadata, "copilot_api_endpoint")
	if baseURL == "" {
		baseURL = out.Attributes["base_url"]
	}
	if baseURL == "" {
		baseURL = copilot.DefaultAPIEndpoint
	}
	out.Attributes["base_url"] = strings.TrimRight(baseURL, "/")
	for key, value := range copilot.RequestHeaders() {
		out.Attributes["header:"+key] = value
	}
	return out
}

func metadataString(metadata map[string]any, key string) string {
	if len(metadata) == 0 {
		return ""
	}
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

func metadataInt64(metadata map[string]any, key string) int64 {
	if len(metadata) == 0 {
		return 0
	}
	switch v := metadata[key].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case int:
		return int64(v)
	}
	return 0
}

func copilotHeadersAsAny() map[string]any {
	headers := copilot.RequestHeaders()
	out := make(map[string]any, len(headers))
	for key, value := range headers {
		out[key] = value
	}
	return out
}

func normalizeCopilotToolCallArguments(payload []byte) []byte {
	if len(payload) == 0 {
		return payload
	}

	// 1. Handle "messages" (standard OpenAI chat completions format)
	messages := gjson.GetBytes(payload, "messages")
	if messages.Exists() && messages.IsArray() {
		for i, msg := range messages.Array() {
			toolCalls := msg.Get("tool_calls")
			if !toolCalls.Exists() || !toolCalls.IsArray() {
				continue
			}

			for j, tc := range toolCalls.Array() {
				fn := tc.Get("function")
				if !fn.Exists() {
					continue
				}

				args := fn.Get("arguments")
				if args.Exists() {
					argStr := strings.TrimSpace(args.String())
					if argStr == "" || !strings.HasPrefix(argStr, "{") || !strings.HasSuffix(argStr, "}") || !gjson.Valid(argStr) {
						path := fmt.Sprintf("messages.%d.tool_calls.%d.function.arguments", i, j)
						if updated, err := sjson.SetBytes(payload, path, "{}"); err == nil {
							payload = updated
						}
					}
				}
			}
		}
	}

	// 2. Handle "input" (OpenAI Responses format / "openai-response")
	input := gjson.GetBytes(payload, "input")
	if input.Exists() && input.IsArray() {
		for i, item := range input.Array() {
			itemType := item.Get("type").String()
			if itemType == "function_call" {
				args := item.Get("arguments")
				if args.Exists() {
					argStr := strings.TrimSpace(args.String())
					if argStr == "" || !strings.HasPrefix(argStr, "{") || !strings.HasSuffix(argStr, "}") || !gjson.Valid(argStr) {
						path := fmt.Sprintf("input.%d.arguments", i)
						if updated, err := sjson.SetBytes(payload, path, "{}"); err == nil {
							payload = updated
						}
					}
				} else {
					// arguments field does not exist, initialize it to "{}"
					path := fmt.Sprintf("input.%d.arguments", i)
					if updated, err := sjson.SetBytes(payload, path, "{}"); err == nil {
						payload = updated
					}
				}
			}
		}
	}

	return payload
}
