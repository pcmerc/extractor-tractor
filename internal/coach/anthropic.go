package coach

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
)

// claude uses the Anthropic API.
type claude struct {
	client anthropic.Client
	model  string
}

func newAnthropic(config Config) (*Coach, error) {
	if config.Key == "" {
		return nil, errors.New("the anthropic coach needs an API key")
	}
	address := config.URL
	if address == "" {
		address = "https://api.anthropic.com"
	}
	base, err := httpx.CheckURL(address, config.Insecure)
	if err != nil {
		return nil, fmt.Errorf("coach address: %w", err)
	}
	client := anthropic.NewClient(
		// Always explicit, so that no environment variable can send messages
		// anywhere but to the host that users are told about.
		option.WithBaseURL(base.String()), option.WithAPIKey(config.Key), option.WithHTTPClient(httpClient()),
	)
	model := config.Model
	if model == "" {
		model = DefaultAnthropicModel
	}
	return &Coach{Where: base.Hostname(), provider: &claude{client, model}}, nil
}

func hasPrefix(model string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

func (c *claude) stream(ctx context.Context, system string, messages []Message, emit func(string) error) error {
	params := anthropic.BetaMessageNewParams{
		Model: c.model,
		// Thinking counts towards this too, so leave room beyond the reply.
		MaxTokens: 4 * maxReplyTokens,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
	}
	for _, message := range messages {
		text := anthropic.NewBetaTextBlock(message.Content)
		turn := anthropic.NewBetaUserMessage(text)
		if message.Role == "assistant" {
			turn = anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{
				Content: []anthropic.BetaContentBlockParamUnion{text},
			}}
		}
		params.Messages = append(params.Messages, turn)
	}
	// Short, conversational answers do well at low effort. Older models do not
	// know this setting.
	if hasPrefix(c.model, "claude-opus-5", "claude-sonnet-5", "claude-haiku-5", "claude-fable-5") {
		params.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow}
	}
	// If a safety filter stops an innocent question, let the API try the model
	// that Anthropic recommends instead.
	if hasPrefix(c.model, "claude-opus-5", "claude-sonnet-5-5", "claude-sonnet-5-6", "claude-fable-5-") {
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}

	stream := c.client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	for stream.Next() {
		switch event := stream.Current().AsAny().(type) {
		case anthropic.BetaRawContentBlockDeltaEvent:
			if delta, ok := event.Delta.AsAny().(anthropic.BetaTextDelta); ok && delta.Text != "" {
				if err := emit(delta.Text); err != nil {
					return err
				}
			}
		case anthropic.BetaRawMessageDeltaEvent:
			if event.Delta.StopReason == anthropic.BetaStopReasonRefusal {
				return ErrDeclined
			}
		}
	}
	if err := stream.Err(); err != nil {
		var failure *anthropic.Error
		if errors.As(err, &failure) {
			// The full error includes the request, and with it the user's text.
			return fmt.Errorf("%w: API status %d", ErrUnavailable, failure.StatusCode)
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}
