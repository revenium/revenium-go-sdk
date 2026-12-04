package anthropic

import (
	"context"
	"testing"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func screenshotToolTurn(content ...anthropicsdk.ToolResultBlockParamContentUnion) []anthropicsdk.MessageParam {
	result := anthropicsdk.ToolResultBlockParam{ToolUseID: "toolu_1", Content: content}
	return []anthropicsdk.MessageParam{
		anthropicsdk.NewUserMessage(anthropicsdk.NewTextBlock("what is on my screen?")),
		anthropicsdk.NewAssistantMessage(anthropicsdk.NewToolUseBlock("toolu_1", map[string]any{}, "screenshot")),
		anthropicsdk.NewUserMessage(anthropicsdk.ContentBlockParamUnion{OfToolResult: &result}),
	}
}

func screenshotResult() anthropicsdk.ToolResultBlockParamContentUnion {
	return anthropicsdk.ToolResultBlockParamContentUnion{OfImage: anthropicsdk.NewImageBlockBase64("image/png", onePixelPNG).OfImage}
}

func textResult() anthropicsdk.ToolResultBlockParamContentUnion {
	return anthropicsdk.ToolResultBlockParamContentUnion{OfText: &anthropicsdk.TextBlockParam{Text: "42"}}
}

func TestDetectVisionContent_ImageInsideToolResult(t *testing.T) {
	assert.True(t, DetectVisionContent(screenshotToolTurn(textResult(), screenshotResult())))
	assert.False(t, DetectVisionContent(screenshotToolTurn(textResult())))
	assert.False(t, DetectVisionContent(screenshotToolTurn()))
}

func screenshotParams() anthropicsdk.MessageNewParams {
	params := messageParams("claude-haiku-4-5-20251001")
	params.Messages = screenshotToolTurn(textResult(), screenshotResult())
	return params
}

func betaScreenshotParams() anthropicsdk.BetaMessageNewParams {
	result := anthropicsdk.BetaToolResultBlockParam{ToolUseID: "toolu_1", Content: []anthropicsdk.BetaToolResultBlockParamContentUnion{
		{OfImage: anthropicsdk.NewBetaImageBlock(anthropicsdk.BetaBase64ImageSourceParam{MediaType: "image/png", Data: onePixelPNG}).OfImage},
	}}
	params := betaParams()
	params.Messages = append(params.Messages,
		anthropicsdk.BetaMessageParam{Role: anthropicsdk.BetaMessageParamRoleAssistant, Content: []anthropicsdk.BetaContentBlockParamUnion{
			anthropicsdk.NewBetaToolUseBlock("toolu_1", map[string]any{}, "screenshot"),
		}},
		anthropicsdk.NewBetaUserMessage(anthropicsdk.BetaContentBlockParamUnion{OfToolResult: &result}),
	)
	return params
}

func TestRecordsOfCallsWithImagesCarryNoAttributes(t *testing.T) {
	calls := map[string]func(t *testing.T, r *ReveniumAnthropic){
		"messages": func(t *testing.T, r *ReveniumAnthropic) {
			_, err := r.Messages().CreateMessage(context.Background(), screenshotParams())
			require.NoError(t, err)
		},
		"messages stream": func(t *testing.T, r *ReveniumAnthropic) {
			stream, err := r.Messages().CreateMessageStream(context.Background(), screenshotParams())
			require.NoError(t, err)
			drainStream(t, stream)
		},
		"beta messages": func(t *testing.T, r *ReveniumAnthropic) {
			_, err := r.BetaMessages().CreateMessage(context.Background(), betaScreenshotParams())
			require.NoError(t, err)
		},
		"beta messages stream": func(t *testing.T, r *ReveniumAnthropic) {
			stream, err := r.BetaMessages().CreateMessageStream(context.Background(), betaScreenshotParams())
			require.NoError(t, err)
			for stream.Next() {
				_ = stream.Current()
			}
			require.NoError(t, stream.Close())
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			newBetaProviderStub(t, betaFinalMessage)
			r, mock := newMeteredAnthropic(t)

			call(t, r)

			assert.NotContains(t, onlyRecord(t, r, mock), "attributes")
		})
	}
}
