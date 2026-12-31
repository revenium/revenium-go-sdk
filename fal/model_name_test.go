package fal

import (
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
)

func modelNameWarnings(recorder *testutil.WarningRecorder) []string {
	var matched []string
	for _, w := range recorder.Warnings() {
		if strings.HasPrefix(w, "Model name") {
			matched = append(matched, w)
		}
	}
	return matched
}

func TestRun_PartnerModelIsRecordedUnderItsOwnNamespaceWithoutAWarning(t *testing.T) {
	warnings := testutil.RecordWarnings(t)

	record := meterFalCall(t, "bria/embed-product", singleImageOutput, map[string]interface{}{"image_url": "https://x/in.png"})

	assert.Equal(t, "fal_ai/bria/embed-product", record["model"])
	assert.NotContains(t, record["model"], "fal-ai/bria")
	assert.Empty(t, modelNameWarnings(warnings))
}

func TestRun_FalOwnModelIsRecordedAsBefore(t *testing.T) {
	warnings := testutil.RecordWarnings(t)

	record := meterFalCall(t, "fal-ai/flux/dev", `{"images":[{"url":"https://x/i.png","width":512,"height":512}]}`, map[string]interface{}{"prompt": "cat"})

	assert.Equal(t, "fal_ai/fal-ai/flux/dev", record["model"])
	assert.Empty(t, modelNameWarnings(warnings))
}

func TestNormalizeModelName(t *testing.T) {
	cases := map[string]string{
		"fal-ai/flux/dev":           "fal_ai/fal-ai/flux/dev",
		"fal_ai/fal-ai/flux/dev":    "fal_ai/fal-ai/flux/dev",
		"bria/embed-product":        "fal_ai/bria/embed-product",
		"fal_ai/bria/embed-product": "fal_ai/bria/embed-product",
	}
	for model, want := range cases {
		t.Run(model, func(t *testing.T) {
			warnings := testutil.RecordWarnings(t)
			assert.Equal(t, want, normalizeModelName(model))
			assert.Empty(t, modelNameWarnings(warnings))
		})
	}
}

func TestNormalizeModelName_WarnsOnlyForAnIdWithoutANamespace(t *testing.T) {
	warnings := testutil.RecordWarnings(t)

	assert.Equal(t, "fal_ai/fal-ai/flux", normalizeModelName("flux"))
	assert.Len(t, modelNameWarnings(warnings), 1)
}
