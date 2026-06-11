package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/apikeypolicy"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/managementasset"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/usageportal"
)

func TestUsagePortalServesHTML(t *testing.T) {
	server := newTestServer(t)
	writeTestManagementAsset(t, server, "<!doctype html><title>Usage Portal</title><main>/usage/</main>")

	req := httptest.NewRequest(http.MethodGet, "/usage", nil)
	rr := httptest.NewRecorder()
	server.engine.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if contentType := rr.Header().Get("Content-Type"); contentType != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", contentType)
	}
	if body := rr.Body.String(); !containsAll(body, "Usage Portal", "/usage/") {
		t.Fatalf("usage portal HTML missing expected content")
	}
}

func TestUsagePortalSupportsHead(t *testing.T) {
	server := newTestServer(t)
	writeTestManagementAsset(t, server, "<!doctype html><title>Usage Portal</title>")

	req := httptest.NewRequest(http.MethodHead, "/usage", nil)
	rr := httptest.NewRecorder()
	server.engine.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if contentType := rr.Header().Get("Content-Type"); contentType != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", contentType)
	}
}

func TestUsagePortalPluralRedirectsToCanonicalPath(t *testing.T) {
	server := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/usages/test-key?window=30d", nil)
	rr := httptest.NewRecorder()
	server.engine.ServeHTTP(rr, req)

	if rr.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusTemporaryRedirect, rr.Body.String())
	}
	if location := rr.Header().Get("Location"); location != "/usage/test-key?window=30d" {
		t.Fatalf("location = %q", location)
	}
}

func TestUsagePortalDataValidatesAPIKey(t *testing.T) {
	server := newTestServer(t)

	t.Run("valid key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/usage/test-key/data?window=30d", nil)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusOK, rr.Body.String())
		}
		var payload struct {
			Active                 bool `json:"active"`
			WindowDays             int  `json:"window_days"`
			UsageStatisticsEnabled bool `json:"usage_statistics_enabled"`
			Series                 []struct {
				Label string `json:"label"`
			} `json:"series"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v body=%s", err, rr.Body.String())
		}
		if !payload.Active {
			t.Fatalf("expected active payload")
		}
		if payload.WindowDays != 30 {
			t.Fatalf("window days = %d, want 30", payload.WindowDays)
		}
		if payload.UsageStatisticsEnabled {
			t.Fatalf("test server should have usage statistics disabled")
		}
	})

	t.Run("today returns hourly series", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/usage/test-key/data?window=1d", nil)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusOK, rr.Body.String())
		}
		var payload struct {
			Series []struct {
				Label string `json:"label"`
			} `json:"series"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v body=%s", err, rr.Body.String())
		}
		if len(payload.Series) != 24 {
			t.Fatalf("today series = %d buckets, want 24", len(payload.Series))
		}
		if payload.Series[0].Label != "00:00" || payload.Series[23].Label != "23:00" {
			t.Fatalf("today labels = %q/%q, want 00:00/23:00", payload.Series[0].Label, payload.Series[23].Label)
		}
	})

	t.Run("quota status", func(t *testing.T) {
		apikeypolicy.ResetForTesting()
		server.cfg.APIKeyMetadata = map[string]config.APIKeyMetadata{
			config.APIKeyID("test-key"): {
				Name:            "Test key",
				QuotaPeriod:     config.APIKeyQuotaPeriodDaily,
				TokenQuotaLimit: 1000,
			},
		}

		req := httptest.NewRequest(http.MethodGet, "/usage/test-key/data?window=7d", nil)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusOK, rr.Body.String())
		}
		var payload struct {
			KeyMetadata struct {
				Name string `json:"name"`
			} `json:"key_metadata"`
			KeyStatus   string `json:"key_status"`
			QuotaStatus struct {
				Period     string `json:"period"`
				TokenQuota struct {
					Used      int64 `json:"used"`
					Limit     int64 `json:"limit"`
					Remaining int64 `json:"remaining"`
					Unlimited bool  `json:"unlimited"`
				} `json:"token_quota"`
			} `json:"quota_status"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v body=%s", err, rr.Body.String())
		}
		if payload.KeyMetadata.Name != "Test key" || payload.KeyStatus != config.APIKeyStatusActive {
			t.Fatalf("identity = name %q status %q, want Test key active", payload.KeyMetadata.Name, payload.KeyStatus)
		}
		if payload.QuotaStatus.Period != config.APIKeyQuotaPeriodDaily {
			t.Fatalf("quota period = %q, want daily", payload.QuotaStatus.Period)
		}
		if payload.QuotaStatus.TokenQuota.Limit != 1000 || payload.QuotaStatus.TokenQuota.Used != 0 || payload.QuotaStatus.TokenQuota.Remaining != 1000 || payload.QuotaStatus.TokenQuota.Unlimited {
			t.Fatalf("token quota = %+v, want used=0 limit=1000 remaining=1000 limited", payload.QuotaStatus.TokenQuota)
		}
	})

	t.Run("invalid key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/usage/bad-key/data", nil)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d body=%s", rr.Code, http.StatusUnauthorized, rr.Body.String())
		}
	})
}

func TestReconcileQuotaStatusWithVisibleUsage(t *testing.T) {
	status := apikeypolicy.QuotaStatus{
		Period: config.APIKeyQuotaPeriodOneTime,
		TokenQuota: apikeypolicy.QuotaMetricInt{
			Limit: 1000,
		},
		USDQuota: apikeypolicy.QuotaMetricFloat{
			Unlimited: true,
		},
	}
	snapshot := usageportal.Snapshot{
		WindowDays: 1,
		Totals: usageportal.Aggregate{
			Requests: 2,
		},
	}
	snapshot.Totals.Tokens.TotalTokens = 650
	snapshot.Totals.CostUSD = 0.002

	reconcileQuotaStatusWithVisibleUsage(&status, snapshot)

	if status.Requests != 2 {
		t.Fatalf("requests = %d, want 2", status.Requests)
	}
	if status.TokenQuota.Used != 650 || status.TokenQuota.Remaining != 350 || status.TokenQuota.Exceeded {
		t.Fatalf("token quota = %+v, want used=650 remaining=350 not exceeded", status.TokenQuota)
	}
	if status.Blocked {
		t.Fatalf("blocked = true, want false")
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}

func writeTestManagementAsset(t *testing.T, server *Server, body string) {
	t.Helper()

	t.Setenv("MANAGEMENT_STATIC_PATH", t.TempDir())
	path := managementasset.FilePath(server.configFilePath)
	if path == "" {
		t.Fatal("management asset path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create management asset dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write management asset: %v", err)
	}
}
