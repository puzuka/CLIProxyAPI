package auth

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

func TestResolveEffectivePrefixForAuth(t *testing.T) {
	tests := []struct {
		name           string
		authPrefix     string
		provider       string
		providerModels map[string]config.ProviderModelsConfig
		want           string
	}{
		{
			name:       "auth prefix takes precedence",
			authPrefix: "auth-prefix",
			provider:   "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{
				"gemini-cli": {Prefix: "provider-prefix"},
			},
			want: "auth-prefix",
		},
		{
			name:       "provider prefix when auth prefix is empty",
			authPrefix: "",
			provider:   "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{
				"gemini-cli": {Prefix: "gmcli"},
			},
			want: "gmcli",
		},
		{
			name:           "empty when no prefix configured",
			authPrefix:     "",
			provider:       "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{},
			want:           "",
		},
		{
			name:       "empty when provider not in config",
			authPrefix: "",
			provider:   "unknown",
			providerModels: map[string]config.ProviderModelsConfig{
				"gemini-cli": {Prefix: "gmcli"},
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				ProviderModels: tt.providerModels,
			}
			m := &Manager{}
			m.runtimeConfig.Store(cfg)

			auth := &Auth{
				Prefix:   tt.authPrefix,
				Provider: tt.provider,
			}

			got := m.resolveEffectivePrefixForAuth(auth)
			if got != tt.want {
				t.Errorf("resolveEffectivePrefixForAuth() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRewriteModelForAuthWithConfig(t *testing.T) {
	tests := []struct {
		name           string
		model          string
		authPrefix     string
		provider       string
		providerModels map[string]config.ProviderModelsConfig
		want           string
	}{
		{
			name:       "strips auth prefix",
			model:      "auth-prefix/gemini-2.5-flash",
			authPrefix: "auth-prefix",
			provider:   "gemini-cli",
			want:       "gemini-2.5-flash",
		},
		{
			name:       "strips provider prefix when auth prefix is empty",
			model:      "gmcli/gemini-2.5-flash",
			authPrefix: "",
			provider:   "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{
				"gemini-cli": {Prefix: "gmcli"},
			},
			want: "gemini-2.5-flash",
		},
		{
			name:       "no strip when prefix doesn't match",
			model:      "other/gemini-2.5-flash",
			authPrefix: "",
			provider:   "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{
				"gemini-cli": {Prefix: "gmcli"},
			},
			want: "other/gemini-2.5-flash",
		},
		{
			name:           "no strip when no prefix configured",
			model:          "gemini-2.5-flash",
			authPrefix:     "",
			provider:       "gemini-cli",
			providerModels: map[string]config.ProviderModelsConfig{},
			want:           "gemini-2.5-flash",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				ProviderModels: tt.providerModels,
			}
			m := &Manager{}
			m.runtimeConfig.Store(cfg)

			auth := &Auth{
				Prefix:   tt.authPrefix,
				Provider: tt.provider,
			}

			got := m.rewriteModelForAuthWithConfig(tt.model, auth)
			if got != tt.want {
				t.Errorf("rewriteModelForAuthWithConfig() = %q, want %q", got, tt.want)
			}
		})
	}
}
