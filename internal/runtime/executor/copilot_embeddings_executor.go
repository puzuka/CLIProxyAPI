package executor

import (
	"context"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/auth/copilot"
	copilottranslator "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/copilot"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	log "github.com/sirupsen/logrus"
)

// isCopilotEmbeddingsRequest reports whether the inbound request targets the
// embeddings endpoint. The router records the inbound HTTP path in Options
// metadata, so a suffix match on "/embeddings" identifies the request
// regardless of the API prefix (/v1, /openai/v1, etc.).
func isCopilotEmbeddingsRequest(opts cliproxyexecutor.Options) bool {
	path := strings.ToLower(helps.PayloadRequestPath(opts))
	return strings.HasSuffix(path, "/embeddings")
}

// executeEmbeddings handles GitHub Copilot embeddings. Unlike chat/responses,
// embeddings are served from the api.github.com REST surface authenticated with
// the long-lived GitHub OAuth token, so this path bypasses the OpenAI-compatible
// executor entirely. The OpenAI request body is translated to GitHub's wire
// shape, posted upstream, and the response is translated back to the
// OpenAI-compatible embeddings shape (honoring the client's encoding_format).
func (e *CopilotExecutor) executeEmbeddings(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	if baseModel == "" {
		baseModel = req.Model
	}

	reporter := helps.NewUsageReporter(ctx, e.Identifier(), baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	githubToken := ""
	if auth != nil {
		githubToken = metadataString(auth.Metadata, "github_access_token")
	}
	if githubToken == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "copilot: github access token is unavailable for embeddings"}
		return resp, err
	}

	original := opts.OriginalRequest
	if len(original) == 0 {
		original = req.Payload
	}
	encodingFormat := copilottranslator.EncodingFormat(original)

	githubBody, errTranslate := copilottranslator.TranslateEmbeddingsRequest(original, baseModel)
	if errTranslate != nil {
		err = statusErr{code: http.StatusBadRequest, msg: errTranslate.Error()}
		return resp, err
	}

	authSvc := copilot.NewCopilotAuthWithProxyURL(e.cfg, copilotProxyURL(auth))

	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL:       copilot.EmbeddingsURL(),
		Method:    http.MethodPost,
		Body:      githubBody,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})

	respBody, status, errReq := authSvc.CreateEmbeddings(ctx, githubToken, githubBody)
	if errReq != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, errReq)
		err = errReq
		return resp, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, status, nil)
	helps.AppendAPIResponseChunk(ctx, e.cfg, respBody)

	if status < 200 || status >= 300 {
		helps.LogWithRequestID(ctx).Debugf("copilot embeddings error, status: %d, message: %s", status, helps.SummarizeErrorBody("application/json", respBody))
		err = statusErr{code: status, msg: string(respBody)}
		return resp, err
	}

	out := copilottranslator.TranslateEmbeddingsResponse(baseModel, respBody, encodingFormat)

	reporter.Publish(ctx, helps.ParseOpenAIUsage(out))
	reporter.EnsurePublished(ctx)

	header := http.Header{}
	header.Set("Content-Type", "application/json")
	resp = cliproxyexecutor.Response{Payload: out, Headers: header}
	return resp, nil
}

// copilotProxyURL returns the per-auth proxy URL when present.
func copilotProxyURL(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	return auth.ProxyURL
}

var _ = util.SetProxy
var _ = log.Errorf
