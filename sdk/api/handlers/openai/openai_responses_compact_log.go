package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v7/sdk/config"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// compactLogDir is the directory where compact trigger-log files are written.
// Resolved relative to the working directory.
const compactLogDir = "logs"

// compactTriggerLogFileMode keeps compact trigger logs private to the runtime
// user because they may contain prompts, tool outputs, and compact summaries.
const compactTriggerLogFileMode = 0o600

// compactLogEntry is the JSON structure written for each compact trigger-log event.
type compactLogEntry struct {
	Timestamp     string          `json:"timestamp"`
	Type          string          `json:"type"`                     // "compact_fallback" or "custom_compact"
	RequestModel  string          `json:"request_model"`            // original model requested by the client
	FallbackModel string          `json:"fallback_model,omitempty"` // the model after rewrite, or custom compact model
	Input         json.RawMessage `json:"input"`                    // compact request body
	Output        json.RawMessage `json:"output"`                   // compact response body
	DurationMs    int64           `json:"duration_ms"`
}

// compactLogDirOnce ensures the log directory is created at most once per process.
var compactLogDirOnce sync.Once

// ensureCompactLogDir creates the compact log directory if it does not exist.
// Errors are logged but never returned — callers must not let directory
// creation failures affect the compact flow.
func ensureCompactLogDir() string {
	dir := compactLogDir
	compactLogDirOnce.Do(func() {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Warnf("compact trigger-log: failed to create log directory %s: %v", dir, err)
		}
	})
	return dir
}

// writeCompactTriggerLog writes a compact input/output log entry to a file in
// the logs/ directory. It is designed to be called from a goroutine — it never
// panics and all errors are swallowed (logged at warn level) so the compact
// response path is completely unaffected.
func writeCompactTriggerLog(requestModel, fallbackModel string, input, output []byte, duration time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			log.Warnf("compact trigger-log: recovered panic: %v", r)
		}
	}()

	now := time.Now()
	entry := compactLogEntry{
		Timestamp:     now.Format(time.RFC3339Nano),
		Type:          "compact_fallback",
		RequestModel:  requestModel,
		FallbackModel: fallbackModel,
		Input:         normalizeRawJSON(input),
		Output:        normalizeRawJSON(output),
		DurationMs:    duration.Milliseconds(),
	}

	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		log.Warnf("compact trigger-log: marshal error: %v", err)
		return
	}
	data = append(data, '\n')

	dir := ensureCompactLogDir()
	filename := compactTriggerLogFilename(now)
	path := filepath.Join(dir, filename)

	if err := os.WriteFile(path, data, compactTriggerLogFileMode); err != nil {
		log.Warnf("compact trigger-log: write error: %v", err)
	}
}

// normalizeRawJSON returns the input as json.RawMessage if it is valid JSON,
// otherwise wraps it in a JSON string so the log entry is always valid JSON.
func normalizeRawJSON(data []byte) json.RawMessage {
	if len(data) == 0 {
		return json.RawMessage(`null`)
	}
	if json.Valid(data) {
		return json.RawMessage(data)
	}
	// Not valid JSON — encode as a JSON string
	escaped, _ := json.Marshal(string(data))
	return json.RawMessage(escaped)
}

// asyncCompactTriggerLog fires writeCompactTriggerLog in a separate goroutine
// if trigger-log is enabled in the config. This is the only entry point the
// Compact handler should call — it checks the config flag, copies the byte
// slices to avoid races with buffer reuse, and launches the goroutine.
func asyncCompactTriggerLog(cfg *sdkconfig.SDKConfig, requestModel, fallbackModel string, input, output []byte, duration time.Duration) {
	if cfg == nil || !cfg.CompactFallback.TriggerLog {
		return
	}
	// Copy slices so the goroutine owns its data — the caller may reuse
	// the original buffers after returning.
	inputCopy := make([]byte, len(input))
	copy(inputCopy, input)
	outputCopy := make([]byte, len(output))
	copy(outputCopy, output)

	go writeCompactTriggerLog(requestModel, fallbackModel, inputCopy, outputCopy, duration)
}

// writeCustomCompactTriggerLog writes a custom compact input/output log entry
// to a file in the logs/ directory. Same safety guarantees as
// writeCompactTriggerLog: never panics, all errors are swallowed.
func writeCustomCompactTriggerLog(requestModel, compactModel string, input, output []byte, duration time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			log.Warnf("custom compact trigger-log: recovered panic: %v", r)
		}
	}()

	now := time.Now()
	entry := compactLogEntry{
		Timestamp:     now.Format(time.RFC3339Nano),
		Type:          "custom_compact",
		RequestModel:  requestModel,
		FallbackModel: compactModel,
		Input:         normalizeRawJSON(input),
		Output:        normalizeRawJSON(output),
		DurationMs:    duration.Milliseconds(),
	}

	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		log.Warnf("custom compact trigger-log: marshal error: %v", err)
		return
	}
	data = append(data, '\n')

	dir := ensureCompactLogDir()
	filename := compactTriggerLogFilename(now)
	path := filepath.Join(dir, filename)

	if err := os.WriteFile(path, data, compactTriggerLogFileMode); err != nil {
		log.Warnf("custom compact trigger-log: write error: %v", err)
	}
}

func compactTriggerLogFilename(t time.Time) string {
	return fmt.Sprintf("compact-%s.log", t.Format("2006-01-02T15-04-05.000000000"))
}

// asyncCustomCompactTriggerLog fires writeCustomCompactTriggerLog in a separate
// goroutine if trigger-log is enabled in the custom-compact config. This is the
// entry point the custom compact path should call.
func asyncCustomCompactTriggerLog(cfg *sdkconfig.SDKConfig, requestModel, compactModel string, input, output []byte, duration time.Duration) {
	if cfg == nil || !cfg.CustomCompact.TriggerLog {
		return
	}
	inputCopy := make([]byte, len(input))
	copy(inputCopy, input)
	outputCopy := make([]byte, len(output))
	copy(outputCopy, output)

	go writeCustomCompactTriggerLog(requestModel, compactModel, inputCopy, outputCopy, duration)
}

// superResponsesLogDir is where super-log files are written (one file per request).
const superResponsesLogDir = "logs/compact"

// superResponsesLogFileMode keeps super-log files private to the runtime user.
const superResponsesLogFileMode = 0o600

// superResponsesLogEntry is the JSON structure for each super-log file.
type superResponsesLogEntry struct {
	Timestamp  string          `json:"timestamp"`
	Endpoint   string          `json:"endpoint"`
	Model      string          `json:"model,omitempty"`
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	Tools      json.RawMessage `json:"tools,omitempty"`
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"`
}

var superResponsesLogSeq uint64

// shouldEnableSuperLog reports whether compact super-logging is active.
func shouldEnableSuperLog(cfg *sdkconfig.SDKConfig) bool {
	return cfg != nil && cfg.Compact.SuperLog
}

// extractToolExcerpts returns tools and tool_choice excerpts from a Responses payload.
func extractToolExcerpts(input []byte) (tools, toolChoice json.RawMessage) {
	if len(input) == 0 {
		return nil, nil
	}
	if toolsResult := gjson.GetBytes(input, "tools"); toolsResult.Exists() {
		tools = json.RawMessage(toolsResult.Raw)
	}
	if toolChoiceResult := gjson.GetBytes(input, "tool_choice"); toolChoiceResult.Exists() {
		toolChoice = json.RawMessage(toolChoiceResult.Raw)
	}
	return tools, toolChoice
}

// buildSuperLogEntry constructs a super-log entry from request/response bytes.
func buildSuperLogEntry(endpoint, model string, input, output []byte, now time.Time) superResponsesLogEntry {
	tools, toolChoice := extractToolExcerpts(input)
	entry := superResponsesLogEntry{
		Timestamp: now.Format(time.RFC3339Nano),
		Endpoint:  endpoint,
		Model:     model,
		Input:     normalizeRawJSON(input),
		Output:    normalizeRawJSON(output),
	}
	if len(tools) > 0 {
		entry.Tools = tools
	}
	if len(toolChoice) > 0 {
		entry.ToolChoice = toolChoice
	}
	return entry
}

// ensureSuperResponsesLogDir creates logs/compact/ if needed. Errors are logged only.
func ensureSuperResponsesLogDir() string {
	dir := superResponsesLogDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Warnf("compact super-log: failed to create log directory %s: %v", dir, err)
	}
	return dir
}

func superResponsesLogFilename(t time.Time) string {
	seq := atomic.AddUint64(&superResponsesLogSeq, 1)
	return fmt.Sprintf("responses-%s-%d.json", t.Format("2006-01-02T15-04-05.000000000"), seq)
}

// writeSuperLogEntryToDir writes a super-log entry to dir. Safe for goroutine use.
func writeSuperLogEntryToDir(dir string, entry superResponsesLogEntry) {
	defer func() {
		if r := recover(); r != nil {
			log.Warnf("compact super-log: recovered panic: %v", r)
		}
	}()

	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		log.Warnf("compact super-log: marshal error: %v", err)
		return
	}
	data = append(data, '\n')

	now := time.Now()
	if entry.Timestamp != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			now = parsed
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Warnf("compact super-log: failed to create log directory %s: %v", dir, err)
		return
	}

	path := filepath.Join(dir, superResponsesLogFilename(now))
	if err := os.WriteFile(path, data, superResponsesLogFileMode); err != nil {
		log.Warnf("compact super-log: write error: %v", err)
	}
}

// writeSuperResponsesLog writes a super-log entry under logs/compact/.
func writeSuperResponsesLog(endpoint, model string, input, output []byte) {
	entry := buildSuperLogEntry(endpoint, model, input, output, time.Now())
	dir := ensureSuperResponsesLogDir()
	writeSuperLogEntryToDir(dir, entry)
}

// asyncSuperResponsesLog fires writeSuperResponsesLog in a background goroutine
// when compact.super-log is enabled in config.
func asyncSuperResponsesLog(cfg *sdkconfig.SDKConfig, endpoint, model string, input, output []byte) {
	if !shouldEnableSuperLog(cfg) {
		return
	}
	inputCopy := make([]byte, len(input))
	copy(inputCopy, input)
	outputCopy := make([]byte, len(output))
	copy(outputCopy, output)
	go writeSuperResponsesLog(endpoint, model, inputCopy, outputCopy)
}

// superLogResponseWriter captures response bytes while delegating to the underlying writer.
type superLogResponseWriter struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w *superLogResponseWriter) Write(b []byte) (int, error) {
	if w.body != nil {
		_, _ = w.body.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *superLogResponseWriter) WriteString(s string) (int, error) {
	if w.body != nil {
		_, _ = w.body.WriteString(s)
	}
	return w.ResponseWriter.WriteString(s)
}

// beginSuperResponsesLog wraps the Gin writer to capture output and returns a
// finish func that must be deferred. Call immediately after reading request
// input when super-log is enabled.
func beginSuperResponsesLog(c *gin.Context, cfg *sdkconfig.SDKConfig, endpoint, model string, input []byte) func() {
	if !shouldEnableSuperLog(cfg) || c == nil {
		return func() {}
	}
	inputCopy := make([]byte, len(input))
	copy(inputCopy, input)
	body := &bytes.Buffer{}
	c.Writer = &superLogResponseWriter{
		ResponseWriter: c.Writer,
		body:           body,
	}
	return func() {
		asyncSuperResponsesLog(cfg, endpoint, model, inputCopy, body.Bytes())
	}
}
