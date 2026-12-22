// Package anthropic is the workbench ai.Provider for Claude through the Anthropic Messages API,
// built on the official Go SDK. It is a separate Go module so hosts that never call Claude keep
// the kernel free of the SDK's dependency tree:
//
//	svc := ai.New(ai.NewKernelSettings(st))
//	anthropic.Register(svc)
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/tp-life/workbench/ai"
)

// Provider streams Claude generations (Settings.Provider "anthropic").
type Provider struct{}

// Register installs the provider on svc under ai.ProviderAnthropic.
func Register(svc *ai.Service) {
	if svc.Providers == nil {
		svc.Providers = map[string]ai.Provider{}
	}
	svc.Providers[ai.ProviderAnthropic] = Provider{}
}

// fallbackModels are the models whose refusals can be re-served by a fallback model
// (server-side, "default" routing) on the Anthropic API.
var fallbackModels = map[string]bool{"claude-fable-5-2": true, "claude-fable-5-1": true, "claude-opus-5-5": true, "claude-opus-5": true, "claude-sonnet-5-5": true}

// Stream implements ai.Provider: one streamed Messages request with the official SDK (its
// default retries included). hc carries the host proxy when Settings.ViaProxy is on.
func (Provider) Stream(ctx context.Context, hc *http.Client, cfg ai.Settings, req ai.Request, onDelta func(string)) (ai.Result, error) {
	if onDelta == nil {
		onDelta = func(string) {}
	}
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey), option.WithHTTPClient(hc)}
	official := cfg.BaseURL == "" || strings.Contains(cfg.BaseURL, "api.anthropic.com")
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	client := sdk.NewClient(opts...)

	msgs := make([]sdk.BetaMessageParam, 0, len(req.Messages))
	for _, m := range req.Messages {
		blocks := make([]sdk.BetaContentBlockParamUnion, 0, len(m.Images)+1)
		for _, img := range m.Images {
			if img.Base64Data == "" {
				continue
			}
			mt := img.MediaType
			if mt == "" {
				mt = "image/jpeg"
			}
			blocks = append(blocks, sdk.NewBetaImageBlock(sdk.BetaBase64ImageSourceParam{
				Data:      img.Base64Data,
				MediaType: sdk.BetaBase64ImageSourceMediaType(mt),
			}))
		}
		if m.Content != "" || len(blocks) == 0 {
			blocks = append(blocks, sdk.NewBetaTextBlock(m.Content))
		}
		if m.Role == "assistant" {
			msgs = append(msgs, sdk.BetaMessageParam{OfAssistant: &sdk.BetaAssistantMessageParam{Content: blocks}})
		} else {
			msgs = append(msgs, sdk.NewBetaUserMessage(blocks...))
		}
	}
	params := sdk.BetaMessageNewParams{
		Model:        cfg.Model,
		MaxTokens:    int64(req.MaxTokens),
		Messages:     msgs,
		OutputConfig: sdk.BetaOutputConfigParam{Effort: sdk.BetaOutputConfigEffort(cfg.Effort)},
	}
	if req.System != "" {
		params.System = []sdk.BetaTextBlockParam{{Text: req.System}}
	}
	if official && fallbackModels[cfg.Model] {
		params.Betas = []sdk.AnthropicBeta{sdk.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = sdk.BetaFallbacksParamOfDefault()
	}

	stream := client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	var out strings.Builder
	model := cfg.Model
	refused := false
	for stream.Next() {
		switch ev := stream.Current().AsAny().(type) {
		case sdk.BetaRawMessageStartEvent:
			if ev.Message.Model != "" {
				model = string(ev.Message.Model)
			}
		case sdk.BetaRawContentBlockDeltaEvent:
			if d, ok := ev.Delta.AsAny().(sdk.BetaTextDelta); ok {
				out.WriteString(d.Text)
				if onDelta != nil {
					onDelta(d.Text)
				}
			}
		case sdk.BetaRawMessageDeltaEvent:
			if ev.Delta.StopReason == sdk.BetaStopReasonRefusal {
				refused = true
			}
		}
	}
	if err := stream.Err(); err != nil {
		return ai.Result{Text: out.String(), Model: model}, anthropicErr(err)
	}
	if refused {
		return ai.Result{Text: out.String(), Model: model}, errors.New("模型拒绝回答这个请求")
	}
	return ai.Result{Text: out.String(), Model: model}, nil
}

func anthropicErr(err error) error {
	var apiErr *sdk.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("API Key 无效或没有权限")
		case http.StatusNotFound:
			return errors.New("模型不存在或接口地址不对")
		case http.StatusTooManyRequests:
			return errors.New("请求太频繁或额度不足，请稍后再试")
		}
		if apiErr.StatusCode >= 500 {
			return fmt.Errorf("模型服务暂时不可用（HTTP %d）", apiErr.StatusCode)
		}
		return fmt.Errorf("模型服务返回错误（HTTP %d）: %s", apiErr.StatusCode, clip(apiErr.Error(), 300))
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("连接模型服务失败: %w", err)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
