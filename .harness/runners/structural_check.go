// .harness/runners/structural_test.go — forward-only layer enforcement for Go.
//
// Reads .harness/config.json + go.mod. For each domain, parses every .go
// file's imports (via go/parser stdlib) and asserts that no internal
// import goes "backward" through the layer order.
//
// Layer assignment: a file's layer = first path segment after `<root>/`.
// E.g. `internal/repo/store.go` belongs to the `repo` layer when
// `domains[0].root == "internal"`.
//
// External imports (stdlib, third-party modules) are ignored — only
// imports starting with `<module-path>/<root>/` are checked.
//
// Exit codes:
//   0 — clean (or only baselined violations)
//   2 — new violations found
//
// Run: go run .harness/runners/structural_test.go [--file <path>]

package main

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Domain struct {
	Name   string   `json:"name"`
	Root   string   `json:"root"`
	Layers []string `json:"layers"`
}

type Config struct {
	Domains []Domain `json:"domains"`
}

type Violation struct {
	File   string
	Line   int
	From   string
	To     string
	Domain string
	Key    string
}

func readModulePath(repoRoot string) (string, error) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile(`(?m)^module\s+(\S+)`)
	m := re.FindStringSubmatch(string(data))
	if len(m) < 2 {
		return "", fmt.Errorf("module declaration not found in go.mod")
	}
	return m[1], nil
}

func readConfig(repoRoot string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(repoRoot, ".harness/config.json"))
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func readBaseline(repoRoot string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(repoRoot, ".harness/structural-baseline.json"))
	if err != nil {
		return out
	}
	var keys []string
	if err := json.Unmarshal(data, &keys); err != nil {
		return out
	}
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// Returns (layerName, domainPtr) or ("", nil) if file doesn't belong to any layer.
func layerOf(relPath string, cfg *Config) (string, *Domain) {
	for i := range cfg.Domains {
		d := &cfg.Domains[i]
		if !strings.HasPrefix(relPath, d.Root+string(os.PathSeparator)) &&
			!strings.HasPrefix(relPath, d.Root+"/") {
			continue
		}
		stripped := strings.TrimPrefix(relPath, d.Root+string(os.PathSeparator))
		stripped = strings.TrimPrefix(stripped, d.Root+"/")
		parts := strings.SplitN(stripped, "/", 2)
		if len(parts) == 0 {
			continue
		}
		first := parts[0]
		for _, l := range d.Layers {
			if l == first {
				return l, d
			}
		}
	}
	return "", nil
}

// For an import path like "github.com/foo/bar/internal/repo/store",
// returns ("repo", domainPtr) when domain.root == "internal" and
// modulePath == "github.com/foo/bar". Returns ("", nil) for external imports.
func importLayer(importPath, modulePath string, cfg *Config) (string, *Domain) {
	prefix := modulePath + "/"
	if !strings.HasPrefix(importPath, prefix) {
		return "", nil
	}
	relPath := strings.TrimPrefix(importPath, prefix)
	return layerOf(relPath, cfg)
}

func indexOf(slice []string, s string) int {
	for i, v := range slice {
		if v == s {
			return i
		}
	}
	return -1
}

func main() {
	repoRoot, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	scopedFile := ""
	jsonOutput := false
	for i, a := range os.Args {
		if a == "--file" && i+1 < len(os.Args) {
			scopedFile = os.Args[i+1]
		}
		if a == "--json" {
			jsonOutput = true
		}
	}

	cfg, err := readConfig(repoRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read .harness/config.json:", err)
		os.Exit(1)
	}
	modulePath, err := readModulePath(repoRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read go.mod:", err)
		os.Exit(1)
	}
	baseline := readBaseline(repoRoot)
	baselineExists := len(baseline) > 0 || fileExists(filepath.Join(repoRoot, ".harness/structural-baseline.json"))

	violations := []Violation{}
	checkedFiles := 0
	fset := token.NewFileSet()
	walkErr := filepath.Walk(repoRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "vendor" || info.Name() == ".git" || strings.HasPrefix(info.Name(), ".") {
				if path == repoRoot {
					return nil
				}
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if scopedFile != "" {
			abs, _ := filepath.Abs(scopedFile)
			if path != abs && path != filepath.Join(repoRoot, scopedFile) {
				return nil
			}
		}
		relPath, _ := filepath.Rel(repoRoot, path)
		srcLayer, srcDomain := layerOf(relPath, cfg)
		if srcDomain == nil {
			return nil
		}
		checkedFiles++
		srcIdx := indexOf(srcDomain.Layers, srcLayer)

		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		for _, imp := range f.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			tgtLayer, tgtDomain := importLayer(impPath, modulePath, cfg)
			if tgtDomain == nil || tgtDomain.Name != srcDomain.Name {
				continue
			}
			tgtIdx := indexOf(tgtDomain.Layers, tgtLayer)
			if srcIdx < tgtIdx {
				key := fmt.Sprintf("%s::%s", relPath, impPath)
				if baseline[key] {
					continue
				}
				violations = append(violations, Violation{
					File:   relPath,
					Line:   fset.Position(imp.Pos()).Line,
					From:   srcLayer,
					To:     tgtLayer,
					Domain: srcDomain.Name,
					Key:    key,
				})
			}
		}
		return nil
	})
	if walkErr != nil {
		fmt.Fprintln(os.Stderr, "walk:", walkErr)
		os.Exit(1)
	}

	// First-run baseline: write current violations + exit 0.
	if !baselineExists && len(violations) > 0 {
		_ = os.MkdirAll(filepath.Join(repoRoot, ".harness"), 0o755)
		keys := make([]string, len(violations))
		for i, v := range violations {
			keys[i] = v.Key
		}
		sort.Strings(keys)
		baselineOut, _ := json.MarshalIndent(keys, "", "  ")
		_ = os.WriteFile(filepath.Join(repoRoot, ".harness/structural-baseline.json"), append(baselineOut, '\n'), 0o644)
		if jsonOutput {
			printJSONResult(violations, nil, "pass", checkedFiles)
		} else {
			fmt.Printf("✓ structural test: baselined %d existing violations (.harness/structural-baseline.json).\n", len(violations))
			fmt.Println("  New violations introduced after this point will block. Existing ones can be fixed incrementally.")
		}
		os.Exit(0)
	}

	if len(violations) == 0 {
		if jsonOutput {
			printJSONResult(nil, nil, "pass", checkedFiles)
		} else {
			fmt.Println("✓ structural test passed")
		}
		os.Exit(0)
	}

	if jsonOutput {
		printJSONResult(violations, nil, "fail", checkedFiles)
	} else {
		for _, v := range violations {
			fmt.Fprintf(os.Stderr, "✖ %s:%d  layer=%s → %s  (must be forward-only)\n", v.File, v.Line, v.From, v.To)
		}
		fmt.Fprintf(os.Stderr, "\n%d new layer violation(s). Fix the import direction.\n", len(violations))
		if len(cfg.Domains) > 0 {
			fmt.Fprintf(os.Stderr, "Layer order for domain %q: %s\n", cfg.Domains[0].Name, strings.Join(cfg.Domains[0].Layers, " → "))
		}
	}
	os.Exit(2)
}

type jsonViolation struct {
	File      string `json:"file"`
	Line      int    `json:"line,omitempty"`
	FromLayer string `json:"fromLayer"`
	ToLayer   string `json:"toLayer"`
	Baselined bool   `json:"baselined"`
}

type jsonResult struct {
	SchemaVersion int             `json:"schemaVersion"`
	Engine        string          `json:"engine"`
	Status        string          `json:"status"`
	Violations    []jsonViolation `json:"violations"`
	BaselinedCount int            `json:"baselinedCount"`
	CheckedFiles  int             `json:"checkedFiles"`
}

func printJSONResult(newViols []Violation, baselined []Violation, status string, checkedFiles int) {
	jv := []jsonViolation{}
	for _, v := range newViols {
		jv = append(jv, jsonViolation{File: v.File, Line: v.Line, FromLayer: v.From, ToLayer: v.To, Baselined: false})
	}
	for _, v := range baselined {
		jv = append(jv, jsonViolation{File: v.File, Line: v.Line, FromLayer: v.From, ToLayer: v.To, Baselined: true})
	}
	if jv == nil {
		jv = []jsonViolation{}
	}
	r := jsonResult{
		SchemaVersion:  1,
		Engine:         "go/parser",
		Status:         status,
		Violations:     jv,
		BaselinedCount: len(baselined),
		CheckedFiles:   checkedFiles,
	}
	b, _ := json.Marshal(r)
	fmt.Println(string(b))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
