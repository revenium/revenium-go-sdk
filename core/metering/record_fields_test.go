package metering

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func recordWith(t *testing.T, op OperationType, metadata map[string]interface{}) map[string]interface{} {
	t.Helper()
	p := NewPayload(op, "model", "OPENAI").Build()
	ApplyMetadata(p, metadata)
	return wireFields(t, p)
}

func TestApplyMetadata_AttributionAndPricingFieldsReachTheCompletionRecord(t *testing.T) {
	record := recordWith(t, OperationChat, map[string]interface{}{
		"agent":                "support-bot",
		"agentVersion":         "2.3.1",
		"squadId":              "squad-7",
		"squadName":            "billing",
		"squadRole":            "triage",
		"transactionName":      "refund-flow",
		"pricingTier":          "BATCH",
		"billingSkipped":       true,
		"skipReason":           SkipReasonFreeTier,
		"costMultiplier":       0.5,
		"requestedServiceTier": "priority",
		"actualServiceTier":    "default",
		"effort":               "high",
		"speed":                "fast",
		"inferenceGeo":         "us",
		"systemPrompt":         "You are terse.",
		"capturePrompts":       true,
	})

	assert.Equal(t, map[string]interface{}{
		"agent":                "support-bot",
		"agentVersion":         "2.3.1",
		"squadId":              "squad-7",
		"squadName":            "billing",
		"squadRole":            "triage",
		"transactionName":      "refund-flow",
		"pricingTier":          "BATCH",
		"billingSkipped":       true,
		"skipReason":           "FREE_TIER",
		"costMultiplier":       0.5,
		"requestedServiceTier": "priority",
		"actualServiceTier":    "default",
		"effort":               "high",
		"speed":                "fast",
		"inferenceGeo":         "us",
		"systemPrompt":         "You are terse.",
	}, pick(record, "agent", "agentVersion", "squadId", "squadName", "squadRole", "transactionName", "pricingTier",
		"billingSkipped", "skipReason", "costMultiplier", "requestedServiceTier", "actualServiceTier", "effort", "speed", "inferenceGeo", "systemPrompt"))
}

func TestApplyMetadata_PromptContextAndSkillFieldsReachTheCompletionRecord(t *testing.T) {
	fields := map[string]interface{}{
		"querySource":                "repl_main_thread:outputStyle:custom",
		"subagentType":               "general-purpose",
		"promptId":                   "0f2b8a54-6c31",
		"clientSurface":              "claude-code",
		"subscriptionTier":           "pro",
		"codingAssistantAccountUuid": "123e4567-e89b-12d3-a456-426614174000",
		"skillName":                  "pdf",
		"skillInvocationTrigger":     "auto",
		"skillSource":                "plugin",
		"skillKind":                  "skill",
		"skillPluginName":            "docs",
		"skillMarketplaceName":       "official",
		"ccrSessionId":               "cse_01HZX3W9QK2M7N4P5R6S8T0V1Y",
		"entrypoint":                 "sdk-cli",
		"modelHost":                  "bedrock",
		"subscriberEmailSource":      "cli-flag",
	}
	metadata := map[string]interface{}{"promptLength": 412}
	for key, value := range fields {
		metadata[key] = value
	}

	record := recordWith(t, OperationChat, metadata)

	for key, value := range fields {
		assert.Equal(t, value, record[key], key)
	}
	assert.Equal(t, float64(412), record["promptLength"])
}

func TestApplyMetadata_SourceTransactionIDAndPriorityTierReachImageAndVideoRecords(t *testing.T) {
	for _, op := range []OperationType{OperationImage, OperationVideo} {
		record := recordWith(t, op, map[string]interface{}{"sourceTransactionId": "tx-source", "priorityTier": "priority"})

		assert.Equal(t, "tx-source", record["sourceTransactionId"], op)
		assert.Equal(t, "priority", record["priorityTier"], op)
	}
}

var audioOnlyFields = []string{"outputAudioTokenCount", "sampleRate", "sourceLanguage", "audioFormat", "isRealtime"}

func TestApplyMetadata_AudioFormatFieldsReachTheAudioRecord(t *testing.T) {
	record := recordWith(t, OperationAudio, map[string]interface{}{
		"outputAudioTokenCount": json.Number("200"), "sampleRate": uint16(24000),
		"sourceLanguage": "es", "audioFormat": "pcm16", "isRealtime": "true",
	})

	assert.Equal(t, map[string]interface{}{
		"outputAudioTokenCount": float64(200), "sampleRate": float64(24000),
		"sourceLanguage": "es", "audioFormat": "pcm16", "isRealtime": true,
	}, pick(record, audioOnlyFields...))
}

func TestApplyMetadata_AudioValuesAtTheirLimitsReachTheAudioRecord(t *testing.T) {
	longestLanguage := strings.Repeat("é", maxSourceLanguageLength)
	longestFormat := strings.Repeat("a", maxAudioFormatLength)
	record := recordWith(t, OperationAudio, map[string]interface{}{
		"outputAudioTokenCount": uint64(maxFloat64ExactInteger), "sampleRate": int32(maxSampleRate),
		"sourceLanguage": longestLanguage, "audioFormat": longestFormat,
	})

	assert.Equal(t, map[string]interface{}{
		"outputAudioTokenCount": float64(maxFloat64ExactInteger), "sampleRate": float64(maxSampleRate),
		"sourceLanguage": longestLanguage, "audioFormat": longestFormat,
	}, pick(record, audioOnlyFields...))
}

func TestApplyMetadata_AudioOnlyFieldsStayOffOtherRecords(t *testing.T) {
	for _, op := range []OperationType{OperationChat, OperationImage, OperationVideo} {
		record := recordWith(t, op, map[string]interface{}{
			"outputAudioTokenCount": 2000, "sampleRate": 16000,
			"sourceLanguage": "es", "audioFormat": "pcm16", "isRealtime": true,
		})

		assert.Empty(t, pick(record, audioOnlyFields...), op)
	}
}

func TestApplyMetadata_AudioValuesThePlatformWouldRefuseAreLeftOff(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value interface{}
	}{
		{"zero sample rate", "sampleRate", 0},
		{"sample rate above int32", "sampleRate", int64(maxSampleRate) + 1},
		{"negative output tokens", "outputAudioTokenCount", -1},
		{"fractional output tokens", "outputAudioTokenCount", 1.5},
		{"output tokens past exact float64", "outputAudioTokenCount", float64(maxFloat64ExactInteger) + 2},
		{"source language too long", "sourceLanguage", strings.Repeat("a", maxSourceLanguageLength+1)},
		{"audio format too long", "audioFormat", strings.Repeat("a", maxAudioFormatLength+1)},
		{"audio format too long in UTF-16 units", "audioFormat", strings.Repeat("🎵", maxAudioFormatLength/2+1)},
		{"realtime not a boolean", "isRealtime", "sometimes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logger := useRecordingLogger(t)
			record := recordWith(t, OperationAudio, map[string]interface{}{c.key: c.value})

			assert.NotContains(t, record, c.key)
			assert.Contains(t, strings.Join(logger.Lines(), "\n"), "leaving "+c.key+" off the usage record")
		})
	}
}

func TestApplyMetadata_SharedPricingFieldsReachEveryMediaRecord(t *testing.T) {
	for _, op := range []OperationType{OperationImage, OperationAudio, OperationVideo} {
		record := recordWith(t, op, map[string]interface{}{
			"agentVersion": "2.3.1", "squadName": "billing", "pricingTier": "batch", "billingSkipped": "true",
			"requestedServiceTier": "flex", "actualServiceTier": "flex",
		})

		assert.Equal(t, map[string]interface{}{
			"agentVersion": "2.3.1", "squadName": "billing", "pricingTier": "BATCH", "billingSkipped": true,
			"requestedServiceTier": "flex", "actualServiceTier": "flex",
		}, pick(record, "agentVersion", "squadName", "pricingTier", "billingSkipped", "requestedServiceTier", "actualServiceTier"), op)
	}
}

func TestApplyMetadata_SkipReasonReachesEveryRecordUnderItsPlatformName(t *testing.T) {
	cases := []struct {
		name     string
		op       OperationType
		reason   string
		wireName string
	}{
		{"free tier", OperationChat, SkipReasonFreeTier, "FREE_TIER"},
		{"rate limited", OperationChat, SkipReasonRateLimited, "RATE_LIMITED"},
		{"quota exceeded", OperationChat, SkipReasonQuotaExceeded, "QUOTA_EXCEEDED"},
		{"content policy violation", OperationChat, SkipReasonContentPolicyViolation, "CONTENT_POLICY_VIOLATION"},
		{"capacity unavailable", OperationChat, SkipReasonCapacityUnavailable, "CAPACITY_UNAVAILABLE"},
		{"service unavailable", OperationChat, SkipReasonServiceUnavailable, "SERVICE_UNAVAILABLE"},
		{"completion in mixed case", OperationChat, "Quota_Exceeded", "QUOTA_EXCEEDED"},
		{"image in lower case with spaces", OperationImage, " rate_limited ", "RATE_LIMITED"},
		{"audio in lower case with spaces", OperationAudio, " rate_limited ", "RATE_LIMITED"},
		{"video in lower case with spaces", OperationVideo, " rate_limited ", "RATE_LIMITED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := recordWith(t, tc.op, map[string]interface{}{"skipReason": tc.reason})

			assert.Equal(t, tc.wireName, record["skipReason"])
		})
	}
}

func TestApplyMetadata_PricingTierAcceptsEveryPlatformTierInAnyCase(t *testing.T) {
	for reported, wireName := range map[string]string{"standard": "STANDARD", " Batch ": "BATCH"} {
		record := recordWith(t, OperationChat, map[string]interface{}{"pricingTier": reported})

		assert.Equal(t, wireName, record["pricingTier"], reported)
	}
}

func TestApplyMetadata_CompletionOnlyFieldsStayOffMediaRecords(t *testing.T) {
	completionOnly := map[string]interface{}{
		"costMultiplier": 0.5, "effort": "high", "systemPrompt": "x", "speed": "fast", "inferenceGeo": "us",
		"ccrSessionId": "cse_01", "entrypoint": "sdk-cli", "modelHost": "bedrock", "subscriberEmailSource": "cli-flag",
		"capturePrompts": true,
	}
	keys := []string{"costMultiplier", "effort", "systemPrompt", "speed", "inferenceGeo",
		"ccrSessionId", "entrypoint", "modelHost", "subscriberEmailSource"}

	assert.Len(t, pick(recordWith(t, OperationChat, completionOnly), keys...), len(keys))
	for _, op := range []OperationType{OperationImage, OperationAudio, OperationVideo} {
		assert.Empty(t, pick(recordWith(t, op, completionOnly), keys...), op)
	}
}

func TestApplyMetadata_AudioSpeedStaysTheTextToSpeechRate(t *testing.T) {
	rate := 1.25
	p := NewPayload(OperationAudio, "tts-1", "OPENAI").WithAudioDetails(AudioDetails{Speed: &rate}).Build()
	ApplyMetadata(p, map[string]interface{}{"speed": "fast"})

	assert.Equal(t, 1.25, wireFields(t, p)["speed"])
}

func TestApplyMetadata_ValuesThePlatformWouldRefuseAreLeftOff(t *testing.T) {
	logger := useRecordingLogger(t)
	record := recordWith(t, OperationChat, map[string]interface{}{
		"pricingTier":    "FREE",
		"effort":         "very high",
		"speed":          strings.Repeat("f", 17),
		"inferenceGeo":   strings.Repeat("g", 17),
		"promptLength":   -1,
		"costMultiplier": math.Inf(1),
		"billingSkipped": "sometimes",
		"agentVersion":   42,
		"skipReason":     "FREE",
		"model":          "kept-out",
	})

	assert.Empty(t, pick(record, "pricingTier", "effort", "speed", "inferenceGeo", "promptLength", "costMultiplier", "billingSkipped", "agentVersion", "skipReason"))
	warnings := strings.Join(logger.Lines(), "\n")
	for _, key := range []string{"pricingTier", "effort", "speed", "inferenceGeo", "promptLength", "costMultiplier", "billingSkipped", "agentVersion", "skipReason"} {
		assert.Contains(t, warnings, "leaving "+key+" off the usage record", key)
	}
}

func TestApplyMetadata_CodingAssistantOriginFieldsAreKeptUpToTheirPlatformLimits(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
		kept  bool
	}{
		{"ccr session id at its limit", "ccrSessionId", strings.Repeat("c", maxCCRSessionIDLength), true},
		{"ccr session id past its limit", "ccrSessionId", strings.Repeat("c", maxCCRSessionIDLength+1), false},
		{"ccr session id with a dot", "ccrSessionId", "cse.01", false},
		{"entrypoint at its limit", "entrypoint", strings.Repeat("e", maxEntrypointLength), true},
		{"entrypoint past its limit", "entrypoint", strings.Repeat("e", maxEntrypointLength+1), false},
		{"entrypoint with a dot", "entrypoint", "sdk.cli_1", true},
		{"entrypoint with a space", "entrypoint", "sdk cli", false},
		{"model host at its limit", "modelHost", strings.Repeat("h", maxModelHostLength), true},
		{"model host past its limit", "modelHost", strings.Repeat("h", maxModelHostLength+1), false},
		{"model host at its limit in UTF-16 units", "modelHost", strings.Repeat("\U0001D11E", maxModelHostLength/2), true},
		{"model host past its limit in UTF-16 units", "modelHost", strings.Repeat("\U0001D11E", maxModelHostLength/2+1), false},
		{"subscriber email source at its limit", "subscriberEmailSource", strings.Repeat("s", maxSubscriberEmailSourceLength), true},
		{"subscriber email source past its limit", "subscriberEmailSource", strings.Repeat("s", maxSubscriberEmailSourceLength+1), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logger := useRecordingLogger(t)
			record := recordWith(t, OperationChat, map[string]interface{}{c.key: c.value})

			if c.kept {
				assert.Equal(t, c.value, record[c.key])
				assert.Empty(t, logger.Lines())
				return
			}
			assert.NotContains(t, record, c.key)
			assert.Contains(t, strings.Join(logger.Lines(), "\n"), "leaving "+c.key+" off the usage record")
		})
	}
}

func TestApplyMetadata_ImageFlagsReachOnlyTheImageRecord(t *testing.T) {
	flags := map[string]interface{}{"revisedPromptProvided": true, "sourceImageProvided": "false"}

	assert.Equal(t, map[string]interface{}{"revisedPromptProvided": true, "sourceImageProvided": false},
		pick(recordWith(t, OperationImage, flags), "revisedPromptProvided", "sourceImageProvided"))
	for _, op := range []OperationType{OperationChat, OperationVideo} {
		assert.Empty(t, pick(recordWith(t, op, flags), "revisedPromptProvided", "sourceImageProvided"), op)
	}
}

func TestApplyMetadata_ImageFlagThatIsNotABooleanIsLeftOff(t *testing.T) {
	logger := useRecordingLogger(t)

	record := recordWith(t, OperationImage, map[string]interface{}{"sourceImageProvided": "sometimes", "revisedPromptProvided": 1})

	assert.Empty(t, pick(record, "sourceImageProvided", "revisedPromptProvided"))
	warnings := strings.Join(logger.Lines(), "\n")
	for _, key := range []string{"sourceImageProvided", "revisedPromptProvided"} {
		assert.Contains(t, warnings, "leaving "+key+" off the usage record", key)
	}
}

func TestApplyMetadata_AgentVersionIsCutToSixtyFourCharacters(t *testing.T) {
	record := recordWith(t, OperationChat, map[string]interface{}{"agentVersion": strings.Repeat("v", 70)})

	assert.Equal(t, strings.Repeat("v", 64), record["agentVersion"])
}

func TestApplyMetadata_BlankValuesCountAsUnset(t *testing.T) {
	forgetWarnedMetadataKeys(t)
	logger := useRecordingLogger(t)
	record := recordWith(t, OperationChat, map[string]interface{}{
		"organizationName": "  ",
		"productName":      "\t",
		"agent":            " ",
		"ticketId":         "  ",
		"traceId":          "\n",
		"errorReason":      "  ",
		"squadName":        "   ",
		"pricingTier":      " ",
		"skipReason":       " ",
	})

	assert.Empty(t, pick(record, "organizationName", "productName", "agent", "ticketId", "traceId", "errorReason", "squadName", "pricingTier", "skipReason"))
	assert.Equal(t, "END", record["stopReason"])
	assert.Empty(t, logger.Lines())
}

func TestApplyMetadata_FilledValuesAreSentAsReceived(t *testing.T) {
	record := recordWith(t, OperationChat, map[string]interface{}{"organizationName": " Acme ", "squadName": " billing "})

	assert.Equal(t, " Acme ", record["organizationName"])
	assert.Equal(t, " billing ", record["squadName"])
}

func forgetWarnedMetadataKeys(t *testing.T) {
	t.Helper()
	clear := func() {
		warnedMetadataKeysMu.Lock()
		defer warnedMetadataKeysMu.Unlock()
		warnedMetadataKeys = map[string]struct{}{}
	}
	clear()
	t.Cleanup(clear)
}

func TestApplyMetadata_WarnsOnceAboutAKeyItDoesNotRecord(t *testing.T) {
	forgetWarnedMetadataKeys(t)
	logger := useRecordingLogger(t)
	metadata := map[string]interface{}{"agentVerison": "2.3.1", "agent": "support-bot", "model": "gpt-4.1-nano"}

	recordWith(t, OperationChat, metadata)
	recordWith(t, OperationChat, metadata)

	warnings := unrecordedKeyWarnings(logger)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `"agentVerison"`)
}

func TestApplyMetadata_RetiredKeysAreIgnoredWithoutAWarning(t *testing.T) {
	tests := []struct {
		key      string
		warnings int
	}{
		{key: "taskId", warnings: 0},
		{key: "audioJobId", warnings: 0},
		{key: "failureCode", warnings: 0},
		{key: "agentVerison", warnings: 1},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			forgetWarnedMetadataKeys(t)
			logger := useRecordingLogger(t)
			metadata := map[string]interface{}{tt.key: "value-1"}

			record := recordWith(t, OperationChat, metadata)
			recordWith(t, OperationChat, metadata)

			assert.NotContains(t, record, tt.key)
			assert.Len(t, unrecordedKeyWarnings(logger), tt.warnings)
		})
	}
}

func unrecordedKeyWarnings(logger *recordingLogger) []string {
	var warnings []string
	for _, line := range logger.Lines() {
		if strings.Contains(line, "is not a field Revenium records") {
			warnings = append(warnings, line)
		}
	}
	return warnings
}

func pick(record map[string]interface{}, keys ...string) map[string]interface{} {
	picked := map[string]interface{}{}
	for _, key := range keys {
		if value, ok := record[key]; ok {
			picked[key] = value
		}
	}
	return picked
}

func TestMarshal_AnAudioRateWinsOverASpeedMode(t *testing.T) {
	rate := 1.25
	p := NewPayload(OperationAudio, "tts-1", "OPENAI").Build()
	p.Speed = &rate
	p.SpeedMode = "fast"

	assert.Equal(t, 1.25, wireFields(t, p)["speed"])
}

func TestMarshal_ACompletionSpeedModeIsSentAsSpeed(t *testing.T) {
	p := NewPayload(OperationChat, "claude-haiku-4-5", "ANTHROPIC").Build()
	p.SpeedMode = "fast"

	assert.Equal(t, "fast", wireFields(t, p)["speed"])
}
