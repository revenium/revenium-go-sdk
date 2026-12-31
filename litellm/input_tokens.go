package litellm

import (
	"strings"

	"github.com/revenium/revenium-go-sdk/core"
)

const (
	claudeModelMarker  = "claude"
	openAIModelSource  = "OPENAI"
	bedrockModelSource = "BEDROCK"
)

func isClaudeModel(model string) bool {
	return strings.Contains(strings.ToLower(model), claudeModelMarker)
}

func isOpenAIModel(model string) bool {
	return ExtractModelSource(model) == openAIModelSource
}

func isBedrockModel(model string) bool {
	return ExtractModelSource(model) == bedrockModelSource
}

func cacheTokensLeftToClient(model string, cacheReadTokens, cacheCreationTokens int64, openAIShapedWrite bool) int64 {
	switch {
	case isClaudeModel(model):
		return cacheReadTokens + cacheCreationTokens
	case isOpenAIModel(model), openAIShapedWrite && !isBedrockModel(model):
		return max(0, cacheCreationTokens)
	default:
		return 0
	}
}

func billableInputTokens(model string, promptTokens, cacheReadTokens, cacheCreationTokens int64, openAIShapedWrite bool) int64 {
	leftToClient := cacheTokensLeftToClient(model, cacheReadTokens, cacheCreationTokens, openAIShapedWrite)
	if promptTokens == 0 || leftToClient == 0 {
		return promptTokens
	}
	billable := promptTokens - leftToClient
	if billable < 0 {
		core.Warn("LiteLLM reported %d prompt tokens for %s, fewer than its %d cache-read and %d cache-creation tokens; metering the prompt count unchanged",
			promptTokens, model, cacheReadTokens, cacheCreationTokens)
		return promptTokens
	}
	return billable
}
