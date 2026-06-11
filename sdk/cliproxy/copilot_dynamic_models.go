// Package cliproxy — GitHub Copilot dynamic model discovery.
//
// This mirrors the Kiro dynamic model flow (see kiro_dynamic_models.go): after
// the static Copilot catalog is registered, an asynchronous fetch hits the live
// {endpoint}/models API and re-registers the merged result so newly-released
// models surface in /v1/models without a static catalog update. The static
// catalog remains in place when the upstream call fails.
package cliproxy

import (
	"context"
	"strings"
	"sync"
	"time"

	copilotauth "github.com/router-for-me/CLIProxyAPI/v7/internal/auth/copilot"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// copilotDynamicFetchTimeout caps each /models call to avoid stalling the
// background updater when the upstream is slow or unreachable.
const copilotDynamicFetchTimeout = 8 * time.Second
const copilotModelProbeTimeout = 20 * time.Second

// copilotModelProbeTTL throttles the live capability probe per auth. Model
// registration is refreshed on every Copilot token refresh (~every 20-30 min),
// but re-probing every model on each refresh hammers the upstream and risks
// GitHub abuse detection, so reuse the previous probe result within this window.
const copilotModelProbeTTL = 6 * time.Hour

var copilotModelProbeSlots = make(chan struct{}, 8)

// copilotLastProbe tracks the last probe time per auth ID for TTL throttling.
var copilotLastProbe sync.Map

// refreshCopilotDynamicModels schedules an asynchronous fetch of the live
// Copilot model list for the given auth and re-registers only models that pass
// a live endpoint-specific probe. Copilot /models can over-report account access,
// so probe success is the source of truth for auth-scoped callable models.
func (s *Service) refreshCopilotDynamicModels(a *coreauth.Auth, excluded []string) {
	if a == nil || a.ID == "" || a.Metadata == nil {
		return
	}
	token := metaString(a.Metadata, "copilot_token")
	if token == "" {
		token = metaString(a.Metadata, "access_token")
	}
	if strings.TrimSpace(token) == "" {
		return
	}

	// Throttle: skip re-probing if we probed this auth within the TTL window.
	if last, ok := copilotLastProbe.Load(a.ID); ok {
		if t, isTime := last.(time.Time); isTime && time.Since(t) < copilotModelProbeTTL {
			return
		}
	}
	copilotLastProbe.Store(a.ID, time.Now())

	authID := a.ID
	provider := strings.ToLower(strings.TrimSpace(a.Provider))
	if provider == "" {
		provider = copilotauth.ProviderKey
	}
	endpoint := metaString(a.Metadata, "copilot_api_endpoint")
	proxyURL := a.ProxyURL
	excludedCopy := append([]string(nil), excluded...)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Warnf("copilot: dynamic model fetch panicked for %s: %v", authID, r)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), copilotDynamicFetchTimeout)
		defer cancel()

		s.cfgMu.RLock()
		cfg := s.cfg
		s.cfgMu.RUnlock()

		authSvc := copilotauth.NewCopilotAuthWithProxyURL(cfg, proxyURL)
		apiModels, err := authSvc.ListModels(ctx, endpoint, token)
		if err != nil {
			copilotLastProbe.Delete(authID)
			log.Debugf("copilot: ListModels failed for %s: %v", authID, err)
			return
		}
		registryAPIModels := toCopilotRegistryModels(apiModels)
		if len(registryAPIModels) == 0 {
			copilotLastProbe.Delete(authID)
			return
		}
		converted := registry.ConvertCopilotAPIModels(registryAPIModels)
		merged := registry.MergeCopilotDynamicWithStaticMetadata(converted, registry.GetCopilotModels())
		merged = applyExcludedModels(merged, excludedCopy)
		verified := verifyCopilotCallableModels(authSvc, authID, endpoint, token, merged)

		embeddingAPIModels := registry.ConvertCopilotEmbeddingAPIModels(registryAPIModels)
		mergedEmbeddings := registry.MergeCopilotEmbeddingModels(registry.GetCopilotEmbeddingModels(), embeddingAPIModels)
		mergedEmbeddings = applyExcludedModels(mergedEmbeddings, excludedCopy)

		verified = append(verified, mergedEmbeddings...)

		// Apply provider prefix to models before registration.
		effectivePrefix := s.resolveEffectivePrefix("", provider)
		if effectivePrefix != "" {
			verified = applyModelPrefixes(verified, effectivePrefix, s.cfg != nil && s.cfg.ForceModelPrefix, provider)
		}
		GlobalModelRegistry().RegisterClient(authID, provider, verified)
		if s.coreManager != nil {
			s.coreManager.ReconcileRegistryModelStates(context.Background(), authID)
			s.coreManager.RefreshSchedulerEntry(authID)
		}
		log.Debugf("copilot: refreshed %d/%d callable models from /models for %s", len(verified), len(merged), authID)
	}()
}

func verifyCopilotCallableModels(authSvc *copilotauth.Auth, authID, endpoint, token string, models []*registry.ModelInfo) []*registry.ModelInfo {
	if authSvc == nil || len(models) == 0 {
		return nil
	}
	staticModels := registry.GetCopilotModels()
	staticMap := make(map[string]bool, len(staticModels))
	for _, m := range staticModels {
		if m != nil {
			staticMap[strings.ToLower(strings.TrimSpace(m.ID))] = true
		}
	}

	verified := make([]*registry.ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil || strings.TrimSpace(model.ID) == "" {
			continue
		}
		isStatic := staticMap[strings.ToLower(strings.TrimSpace(model.ID))]
		ctx, cancel := context.WithTimeout(context.Background(), copilotModelProbeTimeout)
		if !acquireCopilotModelProbeSlot(ctx) {
			cancel()
			log.Debugf("copilot: skipped model probe for %s/%s: %v", authID, model.ID, ctx.Err())
			continue
		}
		result, err := probeCopilotModelForSupportedEndpoint(authSvc, ctx, endpoint, token, model)
		releaseCopilotModelProbeSlot()
		cancel()
		if err != nil {
			log.Debugf("copilot: model probe failed for %s/%s: %v", authID, model.ID, err)
			if isStatic {
				log.Warnf("copilot: static model %s probe failed, but keeping it due to transient error/timeout: %v", model.ID, err)
				verified = append(verified, model)
			}
			continue
		}
		if result != nil && result.Callable {
			verified = append(verified, model)
			continue
		}
		if result == nil {
			log.Debugf("copilot: model probe returned no result for %s/%s", authID, model.ID)
			if isStatic {
				log.Warnf("copilot: static model %s probe returned nil result, keeping it as fallback", model.ID)
				verified = append(verified, model)
			}
			continue
		}
		if result.ModelNotSupported {
			log.Debugf("copilot: skipping unsupported model %s for %s after live probe: status=%d code=%s message=%s", model.ID, authID, result.StatusCode, result.ErrorCode, result.ErrorMessage)
			continue
		}
		if isStatic {
			log.Warnf("copilot: static model %s probe returned status %d (code=%s message=%s), but keeping it due to transient error/status", model.ID, result.StatusCode, result.ErrorCode, result.ErrorMessage)
			verified = append(verified, model)
			continue
		}
		log.Debugf("copilot: skipping non-callable model %s for %s after live probe: status=%d code=%s message=%s", model.ID, authID, result.StatusCode, result.ErrorCode, result.ErrorMessage)
	}
	return verified
}

func probeCopilotModelForSupportedEndpoint(authSvc *copilotauth.Auth, ctx context.Context, endpoint, token string, model *registry.ModelInfo) (*copilotauth.ModelProbeResult, error) {
	if authSvc == nil || model == nil {
		return nil, nil
	}
	if len(model.SupportedEndpoints) == 0 || registry.CopilotSupportsChatCompletions(model.SupportedEndpoints) {
		return authSvc.ProbeChatCompletionModel(ctx, endpoint, token, model.ID)
	}
	if registry.CopilotSupportsResponses(model.SupportedEndpoints) {
		return authSvc.ProbeResponsesModel(ctx, endpoint, token, model.ID)
	}
	return authSvc.ProbeChatCompletionModel(ctx, endpoint, token, model.ID)
}

func acquireCopilotModelProbeSlot(ctx context.Context) bool {
	select {
	case copilotModelProbeSlots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func releaseCopilotModelProbeSlot() {
	select {
	case <-copilotModelProbeSlots:
	default:
	}
}

// toCopilotRegistryModels maps the copilot auth package wire type into the
// registry-local struct so the registry stays decoupled from the auth package.
func toCopilotRegistryModels(models []*copilotauth.CopilotModel) []*registry.CopilotAPIModel {
	out := make([]*registry.CopilotAPIModel, 0, len(models))
	for _, m := range models {
		if m == nil {
			continue
		}
		out = append(out, &registry.CopilotAPIModel{
			ID:                 m.ID,
			Name:               m.Name,
			Type:               m.Capabilities.Type,
			SupportedEndpoints: append([]string(nil), m.SupportedEndpoints...),
			ContextWindow:      m.Capabilities.Limits.MaxContextWindowTokens,
			MaxOutput:          m.Capabilities.Limits.MaxOutputTokens,
			Vision:             m.Capabilities.Supports.Vision,
			ModelPickerEnabled: m.ModelPickerEnabled,
			PolicyState:        m.Policy.State,
		})
	}
	return out
}
