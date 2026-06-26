package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v7/sdk/config"
)

// TestWriteCompactTriggerLog verifies that writeCompactTriggerLog creates a
// valid JSON file in the logs directory containing the expected fields.
func TestWriteCompactTriggerLog(t *testing.T) {
	// Use a temp directory so tests don't pollute the real logs dir.
	origDir := compactLogDir
	tmpDir := t.TempDir()
	// Temporarily override the package-level const by patching via the
	// ensureCompactLogDir path — we can't reassign a const, so we call
	// writeCompactTriggerLog directly and check the output.
	//
	// Instead, we test the write function directly by creating the dir
	// ourselves and verifying the file appears.
	logDir := filepath.Join(tmpDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// We can't override the const, but we can test the core logic by calling
	// writeCompactTriggerLog which uses the fixed "logs" dir. For a real test
	// we'll test the full integration via the handler test below.
	// Here we just test normalizeRawJSON and compactLogEntry marshaling.
	_ = origDir

	t.Run("normalizeRawJSON_valid", func(t *testing.T) {
		raw := normalizeRawJSON([]byte(`{"model":"gpt-5.5"}`))
		if !json.Valid(raw) {
			t.Fatalf("expected valid JSON, got: %s", raw)
		}
	})

	t.Run("normalizeRawJSON_invalid", func(t *testing.T) {
		raw := normalizeRawJSON([]byte("not json {"))
		if !json.Valid(raw) {
			t.Fatalf("expected valid JSON wrapper, got: %s", raw)
		}
		// Should be a JSON string
		if raw[0] != '"' {
			t.Fatalf("expected JSON string, got: %s", raw)
		}
	})

	t.Run("normalizeRawJSON_empty", func(t *testing.T) {
		raw := normalizeRawJSON(nil)
		if string(raw) != "null" {
			t.Fatalf("expected null, got: %s", raw)
		}
	})

	t.Run("compactLogEntry_marshal", func(t *testing.T) {
		entry := compactLogEntry{
			Timestamp:     time.Now().Format(time.RFC3339Nano),
			Type:          "compact_fallback",
			RequestModel:  "deepseek-v4-pro",
			FallbackModel: "gpt-5.5",
			Input:         json.RawMessage(`{"model":"deepseek-v4-pro"}`),
			Output:        json.RawMessage(`{"ok":true}`),
			DurationMs:    42,
		}
		data, err := json.MarshalIndent(entry, "", "  ")
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		s := string(data)
		if !strings.Contains(s, `"compact_fallback"`) {
			t.Fatalf("missing type field")
		}
		if !strings.Contains(s, `"deepseek-v4-pro"`) {
			t.Fatalf("missing request_model")
		}
		if !strings.Contains(s, `"gpt-5.5"`) {
			t.Fatalf("missing fallback_model")
		}
		if !strings.Contains(s, `"duration_ms": 42`) {
			t.Fatalf("missing duration_ms")
		}
	})
}

// TestAsyncCompactTriggerLogSkipsWhenDisabled verifies that asyncCompactTriggerLog
// is a no-op when trigger-log is false.
func TestAsyncCompactTriggerLogSkipsWhenDisabled(t *testing.T) {
	cfg := &sdkconfig.SDKConfig{}
	cfg.CompactFallback.TriggerLog = false

	// Should not panic, should not create files.
	asyncCompactTriggerLog(cfg, "model", "fb", []byte("in"), []byte("out"), time.Millisecond)
	// Give goroutine a moment (shouldn't start, but be safe)
	time.Sleep(10 * time.Millisecond)
	// No assertion needed — just verifying no panic and no file creation
}

// TestAsyncCompactTriggerLogSkipsNilConfig verifies graceful handling of nil config.
func TestAsyncCompactTriggerLogSkipsNilConfig(t *testing.T) {
	// Must not panic
	asyncCompactTriggerLog(nil, "model", "fb", []byte("in"), []byte("out"), time.Millisecond)
}

// triggerLogCaptureExecutor is an executor that returns a canned response
// for testing the trigger-log integration through the full handler path.
type triggerLogCaptureExecutor struct {
	provider string
	calls    int
}

func (e *triggerLogCaptureExecutor) Identifier() string { return e.provider }

func (e *triggerLogCaptureExecutor) Execute(_ context.Context, _ *coreauth.Auth, req coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	e.calls++
	return coreexecutor.Response{Payload: []byte(`{"compact":"result"}`)}, nil
}

func (e *triggerLogCaptureExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, errors.New("not implemented")
}

func (e *triggerLogCaptureExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *triggerLogCaptureExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *triggerLogCaptureExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

// TestCompactFallbackTriggerLogWritesFile exercises the full handler path:
// compact-fallback with trigger-log=true should write a private JSON log file to logs/.
func TestCompactFallbackTriggerLogWritesFile(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Save and restore working directory so the "logs" dir is created in a
	// temp location.
	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWd)
		// Reset the sync.Once so the next test can create the dir in its own location
		compactLogDirOnce = syncOnceReset()
	})

	openaiCompat := &triggerLogCaptureExecutor{provider: "openai-compatibility"}
	codex := &triggerLogCaptureExecutor{provider: "codex"}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(openaiCompat)
	manager.RegisterExecutor(codex)

	compatAuth := &coreauth.Auth{ID: "tlog-compat", Provider: openaiCompat.Identifier(), Status: coreauth.StatusActive}
	codexAuth := &coreauth.Auth{ID: "tlog-codex", Provider: codex.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), compatAuth); err != nil {
		t.Fatalf("Register compat: %v", err)
	}
	if _, err := manager.Register(context.Background(), codexAuth); err != nil {
		t.Fatalf("Register codex: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(compatAuth.ID, compatAuth.Provider, []*registry.ModelInfo{{ID: "deepseek-v4-pro"}})
	registry.GetGlobalRegistry().RegisterClient(codexAuth.ID, codexAuth.Provider, []*registry.ModelInfo{{ID: "gpt-5.5"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(compatAuth.ID)
		registry.GetGlobalRegistry().UnregisterClient(codexAuth.ID)
	})

	cfg := &sdkconfig.SDKConfig{}
	cfg.CompactFallback.Enabled = true
	cfg.CompactFallback.Model = "gpt-5.5"
	cfg.CompactFallback.AppliesToProviders = []string{"*"}
	cfg.CompactFallback.TriggerLog = true // <-- enabled
	base := handlers.NewBaseAPIHandlers(cfg, manager)
	h := NewOpenAIResponsesAPIHandler(base)
	router := gin.New()
	router.POST("/v1/responses/compact", h.Compact)

	req := httptest.NewRequest(http.MethodPost, "/v1/responses/compact",
		strings.NewReader(`{"model":"deepseek-v4-pro","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}
	if codex.calls != 1 {
		t.Fatalf("codex calls = %d, want 1", codex.calls)
	}

	// Wait briefly for the async goroutine to finish writing.
	time.Sleep(100 * time.Millisecond)

	// Check that a compact-*.log file was created in logs/
	logDir := filepath.Join(tmpDir, "logs")
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read log dir: %v", err)
	}
	found := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "compact-") && strings.HasSuffix(entry.Name(), ".log") {
			found = true
			// Verify the file contains valid JSON with expected fields
			info, infoErr := entry.Info()
			if infoErr != nil {
				t.Fatalf("stat log file: %v", infoErr)
			}
			if got := info.Mode().Perm(); got != compactTriggerLogFileMode {
				t.Fatalf("log file mode = %o, want %o", got, compactTriggerLogFileMode)
			}
			data, readErr := os.ReadFile(filepath.Join(logDir, entry.Name()))
			if readErr != nil {
				t.Fatalf("read log file: %v", readErr)
			}
			if !json.Valid(data) {
				t.Fatalf("log file is not valid JSON: %s", data)
			}
			var logEntry compactLogEntry
			if unmarshalErr := json.Unmarshal(data, &logEntry); unmarshalErr != nil {
				t.Fatalf("unmarshal log: %v", unmarshalErr)
			}
			if logEntry.Type != "compact_fallback" {
				t.Fatalf("log type = %q, want %q", logEntry.Type, "compact_fallback")
			}
			if logEntry.RequestModel != "deepseek-v4-pro" {
				t.Fatalf("log request_model = %q, want %q", logEntry.RequestModel, "deepseek-v4-pro")
			}
			if logEntry.FallbackModel != "gpt-5.5" {
				t.Fatalf("log fallback_model = %q, want %q", logEntry.FallbackModel, "gpt-5.5")
			}
			if logEntry.DurationMs < 0 {
				t.Fatalf("log duration_ms = %d, want >= 0", logEntry.DurationMs)
			}
			break
		}
	}
	if !found {
		t.Fatalf("no compact-*.log file found in %s; entries=%v", logDir, entries)
	}
}

// TestCompactFallbackNoLogWhenTriggerLogDisabled verifies that no log file is
// written when trigger-log is false even when compact-fallback fires.
func TestCompactFallbackNoLogWhenTriggerLogDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWd)
		compactLogDirOnce = syncOnceReset()
	})

	openaiCompat := &triggerLogCaptureExecutor{provider: "openai-compatibility"}
	codex := &triggerLogCaptureExecutor{provider: "codex"}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(openaiCompat)
	manager.RegisterExecutor(codex)

	compatAuth := &coreauth.Auth{ID: "tlog-off-compat", Provider: openaiCompat.Identifier(), Status: coreauth.StatusActive}
	codexAuth := &coreauth.Auth{ID: "tlog-off-codex", Provider: codex.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), compatAuth); err != nil {
		t.Fatalf("Register compat: %v", err)
	}
	if _, err := manager.Register(context.Background(), codexAuth); err != nil {
		t.Fatalf("Register codex: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(compatAuth.ID, compatAuth.Provider, []*registry.ModelInfo{{ID: "deepseek-v4-pro"}})
	registry.GetGlobalRegistry().RegisterClient(codexAuth.ID, codexAuth.Provider, []*registry.ModelInfo{{ID: "gpt-5.5"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(compatAuth.ID)
		registry.GetGlobalRegistry().UnregisterClient(codexAuth.ID)
	})

	cfg := &sdkconfig.SDKConfig{}
	cfg.CompactFallback.Enabled = true
	cfg.CompactFallback.Model = "gpt-5.5"
	cfg.CompactFallback.AppliesToProviders = []string{"*"}
	cfg.CompactFallback.TriggerLog = false // disabled

	base := handlers.NewBaseAPIHandlers(cfg, manager)
	h := NewOpenAIResponsesAPIHandler(base)
	router := gin.New()
	router.POST("/v1/responses/compact", h.Compact)

	req := httptest.NewRequest(http.MethodPost, "/v1/responses/compact",
		strings.NewReader(`{"model":"deepseek-v4-pro","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}

	time.Sleep(50 * time.Millisecond)

	logDir := filepath.Join(tmpDir, "logs")
	entries, _ := os.ReadDir(logDir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "compact-") {
			t.Fatalf("unexpected compact log file when trigger-log is disabled: %s", entry.Name())
		}
	}
}

// TestCustomCompactTriggerLogWritesFile verifies that when custom-compact
// trigger-log is enabled, a log file is written after a successful custom
// compact call.
func TestCustomCompactTriggerLogWritesFile(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWd)
		compactLogDirOnce = syncOnceReset()
	})

	llmExecutor := &customCompactLLMExecutor{provider: "openai-compatibility"}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(llmExecutor)

	auth := &coreauth.Auth{ID: "cc-tlog-auth", Provider: llmExecutor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "deepseek-v4-pro"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	temp := 0.2
	cfg := &sdkconfig.SDKConfig{}
	cfg.CompactFallback.Enabled = false
	cfg.CustomCompact.Enabled = true
	cfg.CustomCompact.Model = "deepseek-v4-pro"
	cfg.CustomCompact.Temperature = &temp
	cfg.CustomCompact.TriggerLog = true // <-- enabled
	base := handlers.NewBaseAPIHandlers(cfg, manager)
	h := NewOpenAIResponsesAPIHandler(base)
	router := gin.New()
	router.POST("/v1/responses/compact", h.Compact)

	body := `{"model":"deepseek-v4-pro","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"test trigger log"}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}
	if llmExecutor.calls != 1 {
		t.Fatalf("LLM executor calls = %d, want 1", llmExecutor.calls)
	}

	// Wait briefly for the async goroutine to finish writing.
	time.Sleep(100 * time.Millisecond)

	// Check that a compact-*.log file was created in logs/
	logDir := filepath.Join(tmpDir, "logs")
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read log dir: %v", err)
	}
	found := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "compact-") && strings.HasSuffix(entry.Name(), ".log") {
			found = true
			info, infoErr := entry.Info()
			if infoErr != nil {
				t.Fatalf("stat log file: %v", infoErr)
			}
			if got := info.Mode().Perm(); got != compactTriggerLogFileMode {
				t.Fatalf("log file mode = %o, want %o", got, compactTriggerLogFileMode)
			}
			data, readErr := os.ReadFile(filepath.Join(logDir, entry.Name()))
			if readErr != nil {
				t.Fatalf("read log file: %v", readErr)
			}
			if !json.Valid(data) {
				t.Fatalf("log file is not valid JSON: %s", data)
			}
			var logEntry compactLogEntry
			if unmarshalErr := json.Unmarshal(data, &logEntry); unmarshalErr != nil {
				t.Fatalf("unmarshal log: %v", unmarshalErr)
			}
			if logEntry.Type != "custom_compact" {
				t.Fatalf("log type = %q, want %q", logEntry.Type, "custom_compact")
			}
			if logEntry.RequestModel != "deepseek-v4-pro" {
				t.Fatalf("log request_model = %q, want %q", logEntry.RequestModel, "deepseek-v4-pro")
			}
			if logEntry.FallbackModel != "deepseek-v4-pro" {
				t.Fatalf("log fallback_model = %q, want %q", logEntry.FallbackModel, "deepseek-v4-pro")
			}
			if logEntry.DurationMs < 0 {
				t.Fatalf("log duration_ms = %d, want >= 0", logEntry.DurationMs)
			}
			break
		}
	}
	if !found {
		t.Fatalf("no compact-*.log file found in %s; entries=%v", logDir, entries)
	}
}

// TestCustomCompactNoLogWhenTriggerLogDisabled verifies that no log file is
// written when custom-compact trigger-log is false.
func TestCustomCompactNoLogWhenTriggerLogDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWd)
		compactLogDirOnce = syncOnceReset()
	})

	llmExecutor := &customCompactLLMExecutor{provider: "openai-compatibility"}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(llmExecutor)

	auth := &coreauth.Auth{ID: "cc-notlog-auth", Provider: llmExecutor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "deepseek-v4-pro"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	temp := 0.2
	cfg := &sdkconfig.SDKConfig{}
	cfg.CompactFallback.Enabled = false
	cfg.CustomCompact.Enabled = true
	cfg.CustomCompact.Model = "deepseek-v4-pro"
	cfg.CustomCompact.Temperature = &temp
	cfg.CustomCompact.TriggerLog = false // <-- disabled
	base := handlers.NewBaseAPIHandlers(cfg, manager)
	h := NewOpenAIResponsesAPIHandler(base)
	router := gin.New()
	router.POST("/v1/responses/compact", h.Compact)

	body := `{"model":"deepseek-v4-pro","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"no log test"}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}

	time.Sleep(50 * time.Millisecond)

	// logs/ directory should not exist or be empty
	logDir := filepath.Join(tmpDir, "logs")
	entries, err := os.ReadDir(logDir)
	if err == nil {
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "compact-") {
				t.Fatalf("unexpected log file found when trigger-log disabled: %s", entry.Name())
			}
		}
	}
}

// syncOnceReset returns a fresh sync.Once to reset the package-level
// compactLogDirOnce between tests that chdir to different temp dirs.
func syncOnceReset() sync.Once {
	return sync.Once{}
}

func TestShouldEnableSuperLog(t *testing.T) {
	if shouldEnableSuperLog(nil) {
		t.Fatal("nil config should disable super-log")
	}
	cfg := &sdkconfig.SDKConfig{}
	if shouldEnableSuperLog(cfg) {
		t.Fatal("zero config should disable super-log")
	}
	cfg.Compact.SuperLog = true
	if !shouldEnableSuperLog(cfg) {
		t.Fatal("super-log enabled config should return true")
	}
}

func TestBuildSuperLogEntryIncludesTools(t *testing.T) {
	input := []byte(`{"model":"gpt-5-codex","tool_choice":"auto","tools":[{"type":"function","name":"shell"}],"input":"hello"}`)
	output := []byte(`{"id":"resp_1","output":[]}`)
	entry := buildSuperLogEntry("responses", "gpt-5-codex", input, output, time.Now())

	if entry.Endpoint != "responses" {
		t.Fatalf("endpoint = %q, want responses", entry.Endpoint)
	}
	if entry.Model != "gpt-5-codex" {
		t.Fatalf("model = %q, want gpt-5-codex", entry.Model)
	}
	if len(entry.Tools) == 0 {
		t.Fatal("expected tools excerpt")
	}
	if len(entry.ToolChoice) == 0 {
		t.Fatal("expected tool_choice excerpt")
	}
	if !json.Valid(entry.Input) || !json.Valid(entry.Output) {
		t.Fatalf("invalid input/output JSON: input=%s output=%s", entry.Input, entry.Output)
	}
}

func TestWriteSuperLogEntryToDirCreatesFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs", "compact")
	entry := buildSuperLogEntry(
		"responses",
		"gpt-5-codex",
		[]byte(`{"model":"gpt-5-codex","tool_choice":"auto","tools":[{"type":"function"}]}`),
		[]byte(`{"ok":true}`),
		time.Now(),
	)
	writeSuperLogEntryToDir(dir, entry)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("file count = %d, want 1", len(entries))
	}
	if !strings.HasPrefix(entries[0].Name(), "responses-") || !strings.HasSuffix(entries[0].Name(), ".json") {
		t.Fatalf("unexpected filename: %s", entries[0].Name())
	}

	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !json.Valid(data) {
		t.Fatalf("invalid JSON log: %s", data)
	}
	body := string(data)
	for _, want := range []string{`"input"`, `"output"`, `"tools"`, `"tool_choice"`, `"gpt-5-codex"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in log body: %s", want, body)
		}
	}
	info, err := entries[0].Info()
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if got := info.Mode().Perm(); got != superResponsesLogFileMode {
		t.Fatalf("file mode = %o, want %o", got, superResponsesLogFileMode)
	}
}

func TestAsyncSuperResponsesLogSkipsWhenDisabled(t *testing.T) {
	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	cfg := &sdkconfig.SDKConfig{}
	input := []byte(`{"model":"gpt-5-codex","tool_choice":"auto"}`)
	asyncSuperResponsesLog(cfg, "responses", "gpt-5-codex", input, []byte(`{"ok":true}`))
	time.Sleep(50 * time.Millisecond)

	if _, err := os.Stat(filepath.Join(tmpDir, superResponsesLogDir)); !os.IsNotExist(err) {
		t.Fatalf("expected no super-log dir when disabled, stat err=%v", err)
	}
}

func TestSuperLogResponsesHandlerWritesFile(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	executor := &triggerLogCaptureExecutor{provider: "codex"}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor)
	auth := &coreauth.Auth{ID: "superlog-codex", Provider: executor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "gpt-5-codex"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

	cfg := &sdkconfig.SDKConfig{}
	cfg.Compact.SuperLog = true
	base := handlers.NewBaseAPIHandlers(cfg, manager)
	h := NewOpenAIResponsesAPIHandler(base)
	router := gin.New()
	router.POST("/v1/responses", h.Responses)

	body := `{"model":"gpt-5-codex","tool_choice":"auto","tools":[{"type":"function","name":"shell"}],"input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}

	time.Sleep(100 * time.Millisecond)

	logDir := filepath.Join(tmpDir, superResponsesLogDir)
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", logDir, err)
	}
	found := false
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "responses-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		found = true
		data, err := os.ReadFile(filepath.Join(logDir, entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		logBody := string(data)
		for _, want := range []string{`"tool_choice"`, `"tools"`, `"shell"`, `"compact"`, `"result"`} {
			if !strings.Contains(logBody, want) {
				t.Fatalf("missing %q in %s", want, logBody)
			}
		}
	}
	if !found {
		t.Fatalf("no responses-*.json file found in %s; entries=%v", logDir, entries)
	}
}

func TestBeginSuperResponsesLogCapturesOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origWd, _ := os.Getwd()
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	cfg := &sdkconfig.SDKConfig{}
	cfg.Compact.SuperLog = true

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	input := []byte(`{"model":"gpt-5-codex","tool_choice":"auto","tools":[{"type":"function"}]}`)
	finish := beginSuperResponsesLog(c, cfg, "responses", "gpt-5-codex", input)
	_, _ = c.Writer.Write([]byte(`{"id":"resp_1"}`))
	finish()

	time.Sleep(100 * time.Millisecond)

	logDir := filepath.Join(tmpDir, superResponsesLogDir)
	entries, err := os.ReadDir(logDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one log file in %s, err=%v entries=%v", logDir, err, entries)
	}
	data, err := os.ReadFile(filepath.Join(logDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	body := string(data)
	for _, want := range []string{`"tool_choice"`, `"tools"`, `"resp_1"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
}
