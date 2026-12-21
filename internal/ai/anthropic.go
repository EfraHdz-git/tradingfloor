package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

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

// FederationConfig signs in to Anthropic without an API key: the Cloud Run
// service account's Google ID token (audience https://api.anthropic.com) is
// exchanged for a short-lived Anthropic token under a federation rule.
type FederationConfig struct {
	RuleID, OrganizationID, ServiceAccountID, WorkspaceID string
	// IDToken returns a Google-signed ID token; nil uses the metadata server.
	IDToken func(ctx context.Context) (string, error)
}

const anthropicAudience = "https://api.anthropic.com"

// NewAnthropicFederated builds the Claude provider with workload identity federation.
func NewAnthropicFederated(f FederationConfig, opts ...option.RequestOption) *Anthropic {
	if f.IDToken == nil {
		f.IDToken = metadataIDToken(anthropicAudience)
	}
	cred := option.WithFederationTokenProvider(option.IdentityTokenFunc(f.IDToken), option.FederationOptions{
		FederationRuleID: f.RuleID, OrganizationID: f.OrganizationID, ServiceAccountID: f.ServiceAccountID,
		WorkspaceID: f.WorkspaceID})
	return &Anthropic{client: anthropic.NewClient(append([]option.RequestOption{cred}, opts...)...)}
}

// metadataIDToken fetches a Google ID token for the instance's service account.
func metadataIDToken(audience string) func(ctx context.Context) (string, error) {
	hc := &http.Client{Timeout: 10 * time.Second}
	return func(ctx context.Context) (string, error) {
		u := "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity?format=full&audience=" +
			url.QueryEscape(audience)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		req.Header.Set("Metadata-Flavor", "Google")
		resp, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode != http.StatusOK || len(b) == 0 {
			return "", fmt.Errorf("metadata identity token: HTTP %d", resp.StatusCode)
		}
		return strings.TrimSpace(string(b)), nil
	}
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
		In:        int(msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens),
		CachedIn:  int(msg.Usage.CacheReadInputTokens),
		Out:       int(msg.Usage.OutputTokens),
		Reasoning: int(msg.Usage.OutputTokensDetails.ThinkingTokens),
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
