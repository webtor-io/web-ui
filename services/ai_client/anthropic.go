package ai_client

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/pkg/errors"
)

type anthropicClient struct {
	client     anthropic.Client
	effort     anthropic.OutputConfigEffort
	noThinking map[string]bool
}

// effort is sent as output_config.effort when set. It is a setting of the
// deployment, not of the call: Claude 5.5 models think by default (Haiku 5.5
// at medium), and "low" keeps that short on these short replies, while
// Claude Haiku 4.5 rejects the field, so the empty default sends nothing.
//
// noThinking lists the models sent thinking disabled. Even at effort low,
// Claude Haiku 5.5 spent the whole 1024-token cap of a chips stream on
// thinking (no text) and delayed the first recommendation by 5-9 s; these
// replies are short lists that need no reasoning. A list, not a switch,
// because Claude Sonnet 5.5 answers 400 to disabled thinking.
//
// No temperature is sent: Claude 5.5 models reject any value but the default.
// Prompt caching is GA and needs no beta header.
func newAnthropicClient(key, effort string, noThinking []string, opts ...option.RequestOption) Client {
	opts = append([]option.RequestOption{option.WithAPIKey(key)}, opts...)
	c := &anthropicClient{client: anthropic.NewClient(opts...), effort: anthropic.OutputConfigEffort(effort), noThinking: map[string]bool{}}
	for _, m := range noThinking {
		c.noThinking[strings.TrimSpace(m)] = true
	}
	return c
}

func (*anthropicClient) Provider() Provider { return Anthropic }

func (c *anthropicClient) params(req Request) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model: anthropic.Model(req.Model), MaxTokens: req.MaxTokens,
	}
	if c.effort != "" {
		params.OutputConfig.Effort = c.effort
	}
	if c.noThinking[req.Model] {
		disabled := anthropic.NewThinkingConfigDisabledParam()
		params.Thinking = anthropic.ThinkingConfigParamUnion{OfDisabled: &disabled}
	}
	for _, block := range req.System {
		b := anthropic.TextBlockParam{Text: block.Text}
		if block.Cache {
			b.CacheControl = anthropic.NewCacheControlEphemeralParam()
		}
		params.System = append(params.System, b)
	}
	for _, message := range req.Messages {
		switch message.Role {
		case "user":
			params.Messages = append(params.Messages, anthropic.NewUserMessage(anthropic.NewTextBlock(message.Content)))
		case "assistant":
			params.Messages = append(params.Messages, anthropic.NewAssistantMessage(anthropic.NewTextBlock(message.Content)))
		}
	}
	return params
}

func (c *anthropicClient) CallTool(ctx context.Context, req Request, tool Tool) (ToolResponse, error) {
	params := c.params(req)
	// A forced tool call: Claude Haiku 4.5 and 5.5 accept it (5.5 then skips
	// thinking); Claude Sonnet 5.5 and Opus 5.5 answer 400, so a tool route
	// must not be configured with one of them.
	params.Tools = []anthropic.ToolUnionParam{{OfTool: &anthropic.ToolParam{
		Name: tool.Name, Description: anthropic.String(tool.Description),
		InputSchema: anthropic.ToolInputSchemaParam{Properties: tool.Properties, Required: tool.Required},
	}}}
	params.ToolChoice = anthropic.ToolChoiceParamOfTool(tool.Name)
	resp, err := c.client.Messages.New(ctx, params)
	if err != nil {
		return ToolResponse{}, errors.Wrap(err, "anthropic messages.new")
	}
	usage := Usage{
		Model: string(resp.Model), InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens,
		CacheReadTokens: resp.Usage.CacheReadInputTokens, CacheCreateTokens: resp.Usage.CacheCreationInputTokens,
		StopReason: string(resp.StopReason),
	}
	for _, b := range resp.Content {
		if b.Type == "tool_use" && b.Name == tool.Name {
			if !json.Valid(b.Input) {
				return ToolResponse{Usage: usage}, errors.Errorf("anthropic: invalid tool input for %s", tool.Name)
			}
			return ToolResponse{Input: json.RawMessage(b.Input), Usage: usage}, nil
		}
	}
	return ToolResponse{Usage: usage}, errors.Errorf("anthropic: tool %s not called (stop_reason %s)", tool.Name, resp.StopReason)
}

func (c *anthropicClient) StreamText(ctx context.Context, req Request, onText func(string, Usage)) (Usage, error) {
	stream := c.client.Messages.NewStreaming(ctx, c.params(req))
	defer stream.Close()
	usage := Usage{Model: req.Model}
	complete := false
	for stream.Next() {
		event := stream.Current()
		switch event.Type {
		case "message_start":
			usage.Model = string(event.Message.Model)
			usage.InputTokens = event.Message.Usage.InputTokens
			usage.CacheReadTokens = event.Message.Usage.CacheReadInputTokens
			usage.CacheCreateTokens = event.Message.Usage.CacheCreationInputTokens
		case "content_block_delta":
			if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
				onText(event.Delta.Text, usage)
			}
		case "message_delta":
			if event.Usage.InputTokens > 0 {
				usage.InputTokens = event.Usage.InputTokens
			}
			if event.Usage.OutputTokens > 0 {
				usage.OutputTokens = event.Usage.OutputTokens
			}
			if event.Usage.CacheReadInputTokens > 0 {
				usage.CacheReadTokens = event.Usage.CacheReadInputTokens
			}
			if event.Usage.CacheCreationInputTokens > 0 {
				usage.CacheCreateTokens = event.Usage.CacheCreationInputTokens
			}
			usage.StopReason = string(event.Delta.StopReason)
		case "message_stop":
			complete = true
		}
	}
	if err := stream.Err(); err != nil {
		return usage, errors.Wrap(err, "anthropic stream")
	}
	if err := ctx.Err(); err != nil {
		return usage, err
	}
	if !complete {
		return usage, errors.New("anthropic stream ended without message_stop")
	}
	switch anthropic.StopReason(usage.StopReason) {
	// A safety classifier's decline is a 200 with this stop reason and no
	// (or a cut-off) answer: a failure for the caller, not an empty result.
	case anthropic.StopReasonRefusal:
		return usage, errors.New("anthropic: refused")
	// A cut answer, as OpenAI's response.incomplete. With thinking on, the
	// cap can run out before any text, which would read as an empty result.
	case anthropic.StopReasonMaxTokens:
		return usage, errors.New("anthropic: stopped at max_tokens")
	}
	return usage, nil
}
