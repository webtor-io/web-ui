// Package ai_client shares AI provider selection and SDK adapters across
// Discover recommendations and metadata enrichment.
package ai_client

import (
	"context"
	"encoding/json"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/metrics"
)

const (
	FlagAnthropicAPIKey     = "anthropic-api-key"
	FlagAnthropicEffort     = "anthropic-effort"
	FlagAnthropicNoThinking = "anthropic-no-thinking-models"
	FlagOpenAIAPIKey        = "openai-api-key"
	FlagOpenAIBaseURL       = "openai-base-url"
)

type Provider string

const (
	Anthropic             Provider = "anthropic"
	OpenAI                Provider = "openai"
	DefaultAnthropicModel          = "claude-haiku-4-5-20251001"
	DefaultOpenAIModel             = "gpt-4.1-mini"
)

// SelectProvider depends only on configured credentials, never on reachability.
// Anthropic takes precedence when both keys are present to preserve existing
// deployments. API errors do not switch providers.
func SelectProvider(anthropicKey, openaiKey string) Provider {
	if strings.TrimSpace(anthropicKey) != "" {
		return Anthropic
	}
	if strings.TrimSpace(openaiKey) != "" {
		return OpenAI
	}
	return ""
}

func ProviderFromCLI(c *cli.Context) Provider {
	return SelectProvider(c.String(FlagAnthropicAPIKey), c.String(FlagOpenAIAPIKey))
}

func DefaultModel(provider Provider) string {
	if provider == OpenAI {
		return DefaultOpenAIModel
	}
	return DefaultAnthropicModel
}

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.StringFlag{Name: FlagAnthropicAPIKey, Usage: "Anthropic API key (shared by AI recommendations and enrichment; takes precedence over OpenAI)", EnvVar: "ANTHROPIC_API_KEY"},
		cli.StringSliceFlag{Name: FlagAnthropicNoThinking, Usage: "Anthropic models sent thinking disabled (Claude Haiku 5.5; Sonnet 5.5 rejects it)", EnvVar: "ANTHROPIC_NO_THINKING_MODELS"},
		cli.StringFlag{Name: FlagAnthropicEffort, Usage: "Anthropic output_config.effort for every call (low, medium, high, max); empty sends none, which Claude Haiku 4.5 requires", EnvVar: "ANTHROPIC_EFFORT"},
		cli.StringFlag{Name: FlagOpenAIAPIKey, Usage: "OpenAI API key (shared by AI recommendations and enrichment)", EnvVar: "OPENAI_API_KEY"},
		cli.StringFlag{Name: FlagOpenAIBaseURL, Usage: "OpenAI API base URL", EnvVar: "OPENAI_BASE_URL", Value: "https://api.openai.com/v1"},
	)
}

func New(c *cli.Context) Client {
	provider := ProviderFromCLI(c)
	log.WithField("provider", provider).Info("ai_client: selected configured provider")
	switch provider {
	case Anthropic:
		if strings.TrimSpace(c.String(FlagOpenAIAPIKey)) != "" {
			log.Info("ai_client: both API keys configured — using Anthropic")
		}
		return counted{newAnthropicClient(strings.TrimSpace(c.String(FlagAnthropicAPIKey)), strings.TrimSpace(c.String(FlagAnthropicEffort)), c.StringSlice(FlagAnthropicNoThinking))}
	case OpenAI:
		return counted{newOpenAIClient(strings.TrimSpace(c.String(FlagOpenAIAPIKey)), c.String(FlagOpenAIBaseURL))}
	default:
		log.Info("ai_client: no API key configured — AI features disabled")
		return nil
	}
}

// counted reports every call to webui_ai_calls_total. A provider that stops
// answering (credit spent, a model the configuration names but the API
// rejects) shows only as warnings in the log otherwise.
type counted struct{ Client }

func (c counted) CallTool(ctx context.Context, req Request, tool Tool) (ToolResponse, error) {
	resp, err := c.Client.CallTool(ctx, req, tool)
	metrics.AICall(string(c.Provider()), "tool", err)
	return resp, err
}

func (c counted) StreamText(ctx context.Context, req Request, onText func(string, Usage)) (Usage, error) {
	usage, err := c.Client.StreamText(ctx, req, onText)
	metrics.AICall(string(c.Provider()), "stream", err)
	return usage, err
}

type SystemBlock struct {
	Text  string
	Cache bool // Anthropic cache breakpoint; OpenAI caches prefixes automatically.
}

type Message struct {
	Role    string
	Content string
}

type Request struct {
	Model     string
	MaxTokens int64
	System    []SystemBlock
	Messages  []Message
}

type Tool struct {
	Name        string
	Description string
	// Properties is a map[string]any, or a json.RawMessage to keep their
	// order: a model answers in the order of the schema, and a map is sorted.
	Properties any
	Required   []string
}

type Usage struct {
	Model             string
	InputTokens       int64
	OutputTokens      int64
	CacheReadTokens   int64
	CacheCreateTokens int64
	StopReason        string
}

type ToolResponse struct {
	Input json.RawMessage
	Usage Usage
}

type Client interface {
	Provider() Provider
	CallTool(context.Context, Request, Tool) (ToolResponse, error)
	// StreamText calls onText synchronously for each delta and drains the stream
	// to its terminal event so final token and cache usage is retained.
	StreamText(ctx context.Context, req Request, onText func(string, Usage)) (Usage, error)
}
