package copilot

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	log "github.com/sirupsen/logrus"
)

var (
	// embeddingsURL is the GitHub REST surface that serves Copilot embeddings.
	// Unlike chat/responses (which use the short-lived Copilot token against
	// api.individual.githubcopilot.com), embeddings are authenticated with the
	// long-lived GitHub OAuth token against api.github.com, matching captured
	// VS Code Copilot traffic.
	embeddingsURL = "https://api.github.com/embeddings"
)

const (
	// embeddingsAPIVersion pins the embeddings endpoint to the API version
	// observed in captured traffic. It intentionally differs from the model
	// endpoints and the token-exchange endpoint.
	embeddingsAPIVersion = "2026-01-09"
)

// SetEmbeddingsURLForTest overrides the embeddings URL for testing purposes.
func SetEmbeddingsURLForTest(url string) {
	embeddingsURL = url
}

// CreateEmbeddings posts a GitHub-shaped embeddings request body to the
// api.github.com embeddings endpoint using the GitHub OAuth token as the bearer
// credential. The body is expected to already be in GitHub's wire shape
// ({"inputs":[...],"input_type":"...","embedding_model":"..."}). It returns the
// raw response body and HTTP status so callers can translate the payload.
func (a *Auth) CreateEmbeddings(ctx context.Context, githubToken string, body []byte) ([]byte, int, error) {
	githubToken = strings.TrimSpace(githubToken)
	if githubToken == "" {
		return nil, 0, fmt.Errorf("copilot: github token is empty")
	}
	if len(body) == 0 {
		return nil, 0, fmt.Errorf("copilot: embeddings request body is empty")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, embeddingsURL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("copilot: create embeddings request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+githubToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("OpenAI-Intent", "copilot-panel")
	req.Header.Set("X-Interaction-Type", "copilot-panel")
	req.Header.Set("User-Agent", "GitHubCopilotChat/0.50.1")
	req.Header.Set("X-GitHub-Api-Version", embeddingsAPIVersion)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("copilot: embeddings request failed: %w", err)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("copilot embeddings: close body error: %v", errClose)
		}
	}()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("copilot: read embeddings response: %w", err)
	}
	return respBody, resp.StatusCode, nil
}

// EmbeddingsURL returns the GitHub embeddings endpoint used for Copilot
// embeddings requests. It is exported so callers (e.g. the executor) can record
// the upstream URL in request logs without duplicating the constant.
func EmbeddingsURL() string {
	return embeddingsURL
}
