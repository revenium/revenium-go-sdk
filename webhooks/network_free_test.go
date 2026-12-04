package webhooks

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The other modules run their tests inside core/testutil/sandbox, which
// refuses any request to a host that is not local. This module verifies
// signatures without any network access and does not depend on core, so
// instead of pulling core into its module graph for the sandbox, this test
// fails the day a file here starts using the network, which is when the
// sandbox TestMain has to be added.
func TestPackageUsesNoNetworkSoTheTestSandboxIsNotNeeded(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	require.NotEmpty(t, files)

	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		require.NoError(t, err, file)
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			require.NoError(t, err)
			require.False(t, usesNetwork(path), "%s imports %s: add a TestMain calling sandbox.Run from github.com/revenium/revenium-go-sdk/core/testutil/sandbox, as the other modules do, and remove this test", file, path)
		}
	}
}

const thisModule = "github.com/revenium/revenium-go-sdk/webhooks"

func usesNetwork(importPath string) bool {
	if importPath == "net/url" || importPath == thisModule || strings.HasPrefix(importPath, thisModule+"/") {
		return false
	}
	return importPath == "net" || strings.HasPrefix(importPath, "net/") || importPath == "os/exec" || strings.Contains(importPath, "revenium-go-sdk/")
}

func TestUsesNetwork_ThisModulesOwnPackagesAreNotNetworkDependencies(t *testing.T) {
	cases := map[string]bool{
		thisModule:                       false,
		thisModule + "/internal/signing": false,
		"net/url":                        false,
		"encoding/json":                  false,
		"net/http":                       true,
		"os/exec":                        true,
		"github.com/revenium/revenium-go-sdk/core":   true,
		"github.com/revenium/revenium-go-sdk/openai": true,
	}
	for importPath, want := range cases {
		require.Equal(t, want, usesNetwork(importPath), importPath)
	}
}
