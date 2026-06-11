package registry

import (
	"strings"
	"time"
)

// GetCopilotEmbeddingModels returns the static GitHub Copilot embedding model
// catalog. GitHub serves embeddings from the api.github.com REST surface using
// the long-lived OAuth token (see the copilot executor embeddings path), and the
// live model catalog does not always surface embedding models, so this static
// list guarantees /v1/embeddings is routable for Copilot auths.
//
// The IDs mirror the names observed in captured VS Code Copilot traffic
// (text-embedding-3-small-512) plus the canonical OpenAI name clients default to
// (text-embedding-3-small).
func GetCopilotEmbeddingModels() []*ModelInfo {
	created := int64(1704067200)
	ids := []string{"text-embedding-3-small", "text-embedding-3-small-512"}
	out := make([]*ModelInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, &ModelInfo{
			ID:                        id,
			Object:                    "model",
			Created:                   created,
			OwnedBy:                   "github-copilot",
			Type:                      "copilot",
			DisplayName:               "Copilot " + id,
			Description:               id + " embeddings via GitHub Copilot",
			SupportedInputModalities:  []string{"TEXT"},
			SupportedOutputModalities: []string{"EMBEDDING"},
			SupportedEndpoints:        []string{"/embeddings"},
		})
	}
	return out
}

// ConvertCopilotEmbeddingAPIModels selects embedding-capable entries from a live
// Copilot /models catalog and converts them into ModelInfo. Chat-only entries
// are handled by ConvertCopilotAPIModels; this function is the embeddings
// counterpart so embedding models discovered per-account surface in /v1/models.
func ConvertCopilotEmbeddingAPIModels(models []*CopilotAPIModel) []*ModelInfo {
	if len(models) == 0 {
		return nil
	}
	now := time.Now().Unix()
	out := make([]*ModelInfo, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, m := range models {
		if m == nil || strings.TrimSpace(m.ID) == "" {
			continue
		}
		if !isEmbeddingCopilotAPIModel(m) {
			continue
		}
		if state := strings.TrimSpace(strings.ToLower(m.PolicyState)); state != "" && state != "enabled" {
			continue
		}
		if _, ok := seen[m.ID]; ok {
			continue
		}
		seen[m.ID] = struct{}{}

		name := m.Name
		if name == "" {
			name = m.ID
		}
		out = append(out, &ModelInfo{
			ID:                        m.ID,
			Object:                    "model",
			Created:                   now,
			OwnedBy:                   "github-copilot",
			Type:                      "copilot",
			DisplayName:               "Copilot " + name,
			SupportedInputModalities:  []string{"TEXT"},
			SupportedOutputModalities: []string{"EMBEDDING"},
			SupportedEndpoints:        []string{"/embeddings"},
		})
	}
	return out
}

func isEmbeddingCopilotAPIModel(m *CopilotAPIModel) bool {
	if m == nil {
		return false
	}
	if modelType := strings.TrimSpace(strings.ToLower(m.Type)); modelType == "embeddings" || modelType == "embedding" {
		return true
	}
	return CopilotSupportsEmbeddings(m.SupportedEndpoints)
}

// CopilotSupportsEmbeddings reports whether the supported-endpoints list
// advertises the embeddings endpoint.
func CopilotSupportsEmbeddings(endpoints []string) bool {
	for _, endpoint := range endpoints {
		if normalizeCopilotEndpoint(endpoint) == "/embeddings" {
			return true
		}
	}
	return false
}

// MergeCopilotEmbeddingModels combines a static fallback list with dynamically
// discovered embedding models, deduplicating by ID. Static entries come first so
// the canonical names remain stable; discovered-only models are appended.
func MergeCopilotEmbeddingModels(staticModels, dynamicModels []*ModelInfo) []*ModelInfo {
	seen := make(map[string]struct{}, len(staticModels)+len(dynamicModels))
	out := make([]*ModelInfo, 0, len(staticModels)+len(dynamicModels))
	for _, list := range [][]*ModelInfo{staticModels, dynamicModels} {
		for _, m := range list {
			if m == nil || strings.TrimSpace(m.ID) == "" {
				continue
			}
			if _, ok := seen[m.ID]; ok {
				continue
			}
			seen[m.ID] = struct{}{}
			out = append(out, m)
		}
	}
	return out
}
