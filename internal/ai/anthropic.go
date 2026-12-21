package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic calls Claude through the official SDK.
type Anthropic struct {
	client anthropic.Client
}

func NewAnthropic(apiKey string, opts ...option.RequestOption) *Anthropic {
	return &Anthropic{client: anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...)}
}

func (a *Anthropic) Name() string { return "anthropic" }

func (a *Anthropic) Generate(ctx context.Context, model, effort string, req Request) (json.RawMessage, Usage, error) {
	p := anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: int64(req.MaxTokens),
		// Stable per-agent instructions are cached; the market snapshot is not.
		System: []anthropic.BetaTextBlockParam{{Text: req.System,
			CacheControl: anthropic.BetaCacheControlEphemeralParam{}}},
		Messages: []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt))},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffort(effort),
			Format: anthropic.BetaJSONOutputFormatParam{Schema: req.Schema},
		},
	}
	// Thinking is left unset: always on for Opus 5.5, depth set by effort.
	// Server-side fallback re-serves a declined request on another model
	// inside the same call (not offered for Haiku).
	if !strings.Contains(model, "haiku") {
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		p.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}
	msg, err := a.client.Beta.Messages.New(ctx, p)
	if err != nil {
		return nil, Usage{}, err
	}
	u := Usage{
		In:       int(msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens),
		CachedIn: int(msg.Usage.CacheReadInputTokens),
		Out:      int(msg.Usage.OutputTokens),
	}
	switch msg.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return nil, u, fmt.Errorf("claude declined (%s)", msg.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return nil, u, fmt.Errorf("claude: hit max_tokens")
	}
	var text strings.Builder
	for _, b := range msg.Content {
		if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	return json.RawMessage(text.String()), u, nil
}
