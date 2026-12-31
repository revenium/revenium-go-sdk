package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"slices"
	"strings"
	"testing"
)

const (
	streamingThinkingTokens    = "MessageDeltaUsage.OutputTokensDetails.ThinkingTokens"
	nonStreamingThinkingTokens = "Usage.OutputTokensDetails.ThinkingTokens"
	chatTotalTokens            = "CompletionUsage.TotalTokens"
	responsesTotalTokens       = "ResponseUsage.TotalTokens"
	fiveMinuteCacheWrites      = "CacheCreation.Ephemeral5mInputTokens"
	oneHourCacheWrites         = "CacheCreation.Ephemeral1hInputTokens"
)

func configuredProvider(t *testing.T, name string) provider {
	t.Helper()
	for _, p := range providers {
		if p.name == name {
			return p
		}
	}
	t.Fatalf("%s provider not configured", name)
	return provider{}
}

func installedTypeSources(t *testing.T, p provider) map[string]string {
	t.Helper()
	version, err := installedVersion(repoRoot(), p)
	if err != nil {
		t.Fatal(err)
	}
	info, err := downloadModule(p.module + "@" + version)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := loadSources(info.Dir, p.typeFiles)
	if err != nil {
		t.Fatal(err)
	}
	return sources
}

func withoutField(t *testing.T, sources map[string]string, structName, fieldName string) map[string]string {
	t.Helper()
	edited := map[string]string{}
	removed := false
	for name, src := range sources {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			spec, ok := node.(*ast.TypeSpec)
			if !ok || spec.Name.Name != structName {
				return true
			}
			structType := spec.Type.(*ast.StructType)
			structType.Fields.List = slices.DeleteFunc(structType.Fields.List, func(field *ast.Field) bool {
				matches := len(field.Names) == 1 && field.Names[0].Name == fieldName
				removed = removed || matches
				return matches
			})
			return false
		})
		var out bytes.Buffer
		if err := printer.Fprint(&out, fset, file); err != nil {
			t.Fatal(err)
		}
		edited[name] = out.String()
	}
	if !removed {
		t.Fatalf("%s.%s not found in installed sources", structName, fieldName)
	}
	return edited
}

func TestConsumedPathsAreQualifiedByTheRootTheyAreReadFrom(t *testing.T) {
	p := configuredProvider(t, "anthropic")
	consumed, err := consumedPaths(repoRoot(), p)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{streamingThinkingTokens, nonStreamingThinkingTokens, fiveMinuteCacheWrites, oneHourCacheWrites} {
		if !consumed[path] {
			t.Errorf("consumed paths miss %s: %v", path, consumed)
		}
	}
	for path := range consumed {
		root, _, _ := strings.Cut(path, ".")
		if !slices.Contains(p.usageRoots, root) {
			t.Errorf("consumed path %s is not qualified by a usage root", path)
		}
	}
}

type removal struct {
	structName string
	fieldName  string
}

func TestFieldRemovedFromOneUsageRootFailsNamingThatRoot(t *testing.T) {
	cases := []struct {
		name         string
		provider     string
		removal      *removal
		wantRemoved  []string
		wantRetained []string
	}{
		{
			name:         "anthropic unchanged upstream",
			provider:     "anthropic",
			wantRetained: []string{streamingThinkingTokens, nonStreamingThinkingTokens},
		},
		{
			name:         "anthropic streaming root loses output token details",
			provider:     "anthropic",
			removal:      &removal{"MessageDeltaUsage", "OutputTokensDetails"},
			wantRemoved:  []string{streamingThinkingTokens},
			wantRetained: []string{nonStreamingThinkingTokens},
		},
		{
			name:         "anthropic non-streaming root loses output token details",
			provider:     "anthropic",
			removal:      &removal{"Usage", "OutputTokensDetails"},
			wantRemoved:  []string{nonStreamingThinkingTokens},
			wantRetained: []string{streamingThinkingTokens},
		},
		{
			name:         "anthropic cache creation loses the five minute split",
			provider:     "anthropic",
			removal:      &removal{"CacheCreation", "Ephemeral5mInputTokens"},
			wantRemoved:  []string{fiveMinuteCacheWrites},
			wantRetained: []string{oneHourCacheWrites},
		},
		{
			name:         "openai unchanged upstream",
			provider:     "openai",
			wantRetained: []string{chatTotalTokens, responsesTotalTokens},
		},
		{
			name:         "openai responses root loses total tokens",
			provider:     "openai",
			removal:      &removal{"ResponseUsage", "TotalTokens"},
			wantRemoved:  []string{responsesTotalTokens},
			wantRetained: []string{chatTotalTokens},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := configuredProvider(t, tc.provider)
			root := repoRoot()
			consumed, err := consumedPaths(root, p)
			if err != nil {
				t.Fatal(err)
			}
			mapped, err := mapperValues(root, p)
			if err != nil {
				t.Fatal(err)
			}
			sources := installedTypeSources(t, p)
			latestSources := sources
			if tc.removal != nil {
				latestSources = withoutField(t, sources, tc.removal.structName, tc.removal.fieldName)
			}
			installed, err := parseSurface(sources, p.stopReason)
			if err != nil {
				t.Fatal(err)
			}
			latest, err := parseSurface(latestSources, p.stopReason)
			if err != nil {
				t.Fatal(err)
			}
			r, err := compare(p, consumed, installed, latest, mapped)
			if err != nil {
				t.Fatal(err)
			}
			if r.failed() != (tc.removal != nil) {
				t.Errorf("failed() = %v with removal %v; removed %v", r.failed(), tc.removal, r.removed)
			}
			for _, path := range tc.wantRemoved {
				if !slices.Contains(r.removed, path) {
					t.Errorf("removed %v does not name %s", r.removed, path)
				}
			}
			for _, path := range tc.wantRetained {
				if slices.Contains(r.removed, path) {
					t.Errorf("removed %v names %s, which upstream still has", r.removed, path)
				}
			}
		})
	}
}
