package ai

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/store"
)

// AI providers.
const (
	ProviderAnthropic = "anthropic" // Claude through the Anthropic API
	ProviderOpenAI    = "openai"    // any OpenAI-compatible chat completions endpoint (DeepSeek, Qwen, …)
)

// Settings configure the workbench's language model, speech-to-text and text-to-speech (one
// encrypted app_settings row, key "ai"). API keys are never sent to the browser.
type Settings struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key,omitempty"`
	// Effort is the Claude effort level (low | medium | high); ignored by OpenAI-compatible APIs.
	Effort string `json:"effort"`
	// ViaProxy routes AI requests through the host's local proxy (Service.ProxyResolver).
	ViaProxy bool `json:"via_proxy"`
	// HasKey is set in responses instead of the key itself.
	HasKey bool `json:"has_key"`

	// Optional speech-to-text: an OpenAI-compatible
	// /audio/transcriptions endpoint (Whisper and alike). Empty ASRBaseURL = not configured;
	// an empty ASRAPIKey reuses APIKey. Only ever called when the user clicks 转写.
	ASRBaseURL string `json:"asr_base_url,omitempty"`
	ASRModel   string `json:"asr_model,omitempty"`
	ASRAPIKey  string `json:"asr_api_key,omitempty"`
	HasASRKey  bool   `json:"has_asr_key,omitempty"`
	// ClearASRKey is a request flag (never stored): drop the saved ASR key.
	ClearASRKey bool `json:"clear_asr_key,omitempty"`

	// Optional text-to-speech for 听书: an OpenAI-compatible /audio/speech endpoint (OpenAI
	// gpt-4o-mini-tts, SiliconFlow CosyVoice, a local Kokoro server, …). Empty TTSBaseURL = not
	// configured (the reader falls back to the browser's voices); an empty TTSAPIKey reuses
	// APIKey. TTSInstructions is the speaking-style prompt for models that take one.
	TTSBaseURL      string `json:"tts_base_url,omitempty"`
	TTSModel        string `json:"tts_model,omitempty"`
	TTSVoice        string `json:"tts_voice,omitempty"`
	TTSInstructions string `json:"tts_instructions,omitempty"`
	TTSAPIKey       string `json:"tts_api_key,omitempty"`
	HasTTSKey       bool   `json:"has_tts_key,omitempty"`
	// ClearTTSKey is a request flag (never stored): drop the saved TTS key.
	ClearTTSKey bool `json:"clear_tts_key,omitempty"`
}

// TTSConfigured reports whether text-to-speech can be called. Local servers often need no key.
func (c Settings) TTSConfigured() bool {
	return c.TTSBaseURL != "" && c.TTSModel != "" && c.TTSVoice != ""
}

// TTSKey is the key used for text-to-speech.
func (c Settings) TTSKey() string {
	if c.TTSAPIKey != "" {
		return c.TTSAPIKey
	}
	return c.APIKey
}

const maxTTSInstructions = 1000

// DefaultGeminiTTSModel is the speech model used when a Gemini endpoint is set without one.
const DefaultGeminiTTSModel = "gemini-3.8-flash-lite-tts"

// GeminiNativeTTS reports whether a TTS base URL is the Gemini API itself (native
// models/{model}:generateContent with an AUDIO response) rather than an OpenAI-compatible
// /audio/speech endpoint: the Google host, or a reverse proxy of it ending in /v1beta or
// /v1alpha. Gemini's own OpenAI-compatibility path (…/openai) has no speech route, so it is
// treated as native too.
func GeminiNativeTTS(base string) bool {
	b := strings.TrimRight(strings.ToLower(strings.TrimSpace(base)), "/")
	if b == "" {
		return false
	}
	return strings.Contains(b, "generativelanguage.googleapis.com") ||
		strings.HasSuffix(b, "/v1beta") || strings.HasSuffix(b, "/v1alpha")
}

func normalizeTTS(in *Settings) error {
	in.TTSBaseURL = strings.TrimRight(strings.TrimSpace(in.TTSBaseURL), "/")
	in.TTSModel = strings.TrimSpace(in.TTSModel)
	in.TTSVoice = strings.TrimSpace(in.TTSVoice)
	in.TTSInstructions = strings.TrimSpace(in.TTSInstructions)
	if r := []rune(in.TTSInstructions); len(r) > maxTTSInstructions {
		in.TTSInstructions = string(r[:maxTTSInstructions])
	}
	if in.TTSBaseURL != "" && !strings.HasPrefix(in.TTSBaseURL, "https://") && !strings.HasPrefix(in.TTSBaseURL, "http://") {
		return errors.New("朗读接口地址必须以 http:// 或 https:// 开头")
	}
	gemini := GeminiNativeTTS(in.TTSBaseURL)
	if in.TTSBaseURL != "" && in.TTSModel == "" {
		in.TTSModel = "gpt-4o-mini-tts"
		if gemini {
			in.TTSModel = DefaultGeminiTTSModel
		}
	}
	if in.TTSBaseURL != "" && in.TTSVoice == "" {
		in.TTSVoice = "coral"
		if gemini {
			in.TTSVoice = "Kore"
		}
	}
	in.ClearTTSKey = false
	in.HasTTSKey = false
	return nil
}

// ASRConfigured reports whether speech-to-text can be called.
func (c Settings) ASRConfigured() bool {
	return c.ASRBaseURL != "" && c.ASRModel != "" && (c.ASRAPIKey != "" || c.APIKey != "")
}

// ASRKey is the key used for speech-to-text.
func (c Settings) ASRKey() string {
	if c.ASRAPIKey != "" {
		return c.ASRAPIKey
	}
	return c.APIKey
}

func normalizeASR(in *Settings) error {
	in.ASRBaseURL = strings.TrimRight(strings.TrimSpace(in.ASRBaseURL), "/")
	in.ASRModel = strings.TrimSpace(in.ASRModel)
	if in.ASRBaseURL != "" && !strings.HasPrefix(in.ASRBaseURL, "https://") && !strings.HasPrefix(in.ASRBaseURL, "http://") {
		return errors.New("语音转写接口地址必须以 http:// 或 https:// 开头")
	}
	if in.ASRBaseURL != "" && in.ASRModel == "" {
		in.ASRModel = "whisper-1"
	}
	in.ClearASRKey = false
	in.HasASRKey = false
	return nil
}

// DefaultAISettings is used until the user saves settings.
func DefaultSettings() Settings {
	return Settings{Provider: ProviderAnthropic, Model: "claude-opus-5-5", Effort: "medium"}
}

// SettingsKey is the app_settings row holding Settings (sealed JSON).
const SettingsKey = "ai"

// SettingsStore persists Settings. GetAISettings returns the stored settings (keys included)
// merged over DefaultSettings with the Has*Key flags set; SaveAISettings validates and stores an
// edit from the settings UI (see PrepareSave) and records the preferences sync change.
type SettingsStore interface {
	GetAISettings() (Settings, error)
	SaveAISettings(in Settings, clearKey bool) (Settings, error)
}

// WithKeyFlags sets the Has*Key response flags from the stored keys.
func (c Settings) WithKeyFlags() Settings {
	c.HasKey = c.APIKey != ""
	c.HasASRKey = c.ASRAPIKey != ""
	c.HasTTSKey = c.TTSAPIKey != ""
	return c
}

// Redacted returns c without any API key, for responses to the browser.
func (c Settings) Redacted() Settings {
	c = c.WithKeyFlags()
	c.APIKey, c.ASRAPIKey, c.TTSAPIKey = "", "", ""
	return c
}

func normalizeEffort(e string) string {
	switch e {
	case "low", "medium", "high":
		return e
	}
	return "medium"
}

// PrepareSave validates an edit from the settings UI against the current stored settings cur and
// returns what to store: an empty key keeps the saved one unless clearKey (or ClearASRKey /
// ClearTTSKey) is set. Request-only flags are cleared.
func PrepareSave(cur, in Settings, clearKey bool) (Settings, error) {
	in.Provider = strings.TrimSpace(in.Provider)
	if in.Provider != ProviderAnthropic && in.Provider != ProviderOpenAI {
		return cur, errors.New("未知的模型服务类型")
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.BaseURL != "" && !strings.HasPrefix(in.BaseURL, "https://") && !strings.HasPrefix(in.BaseURL, "http://") {
		return cur, errors.New("接口地址必须以 http:// 或 https:// 开头")
	}
	if in.Provider == ProviderOpenAI && in.BaseURL == "" {
		return cur, errors.New("OpenAI 兼容接口需要填写接口地址，例如 https://api.deepseek.com/v1")
	}
	in.Model = strings.TrimSpace(in.Model)
	if in.Model == "" {
		return cur, errors.New("请填写模型名称")
	}
	in.Effort = normalizeEffort(in.Effort)
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.APIKey == "" && !clearKey {
		in.APIKey = cur.APIKey
	}
	in.ASRAPIKey = strings.TrimSpace(in.ASRAPIKey)
	if in.ASRAPIKey == "" && !in.ClearASRKey {
		in.ASRAPIKey = cur.ASRAPIKey
	}
	if err := normalizeASR(&in); err != nil {
		return cur, err
	}
	in.TTSAPIKey = strings.TrimSpace(in.TTSAPIKey)
	if in.TTSAPIKey == "" && !in.ClearTTSKey {
		in.TTSAPIKey = cur.TTSAPIKey
	}
	if err := normalizeTTS(&in); err != nil {
		return cur, err
	}
	in.HasKey = false
	return in, nil
}

// PrepareSync normalizes settings arriving from sync or a restore. Without includeSecrets the
// device keeps its own keys (cur), so sync with credentials off never wipes or uploads them.
func PrepareSync(cur, in Settings, includeSecrets bool) Settings {
	if in.Provider != ProviderAnthropic && in.Provider != ProviderOpenAI {
		in.Provider = ProviderAnthropic
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	in.Effort = normalizeEffort(in.Effort)
	if includeSecrets {
		in.APIKey = strings.TrimSpace(in.APIKey)
		in.ASRAPIKey = strings.TrimSpace(in.ASRAPIKey)
		in.TTSAPIKey = strings.TrimSpace(in.TTSAPIKey)
	} else {
		in.APIKey = cur.APIKey
		in.ASRAPIKey = cur.ASRAPIKey
		in.TTSAPIKey = cur.TTSAPIKey
	}
	if normalizeASR(&in) != nil {
		in.ASRBaseURL, in.ASRModel = "", ""
	}
	if normalizeTTS(&in) != nil {
		in.TTSBaseURL, in.TTSModel, in.TTSVoice, in.TTSInstructions = "", "", "", ""
	}
	in.HasKey = false
	return in
}

// KernelSettings is the SettingsStore over a workbench store: sealed app_settings["ai"], with a
// ("preferences", "pref", "ai") sync change on every local save (the same entity flagship
// distributions use, so settings sync across both).
type KernelSettings struct{ st *store.Store }

// NewKernelSettings returns the default SettingsStore for st.
func NewKernelSettings(st *store.Store) *KernelSettings { return &KernelSettings{st: st} }

func (k *KernelSettings) GetAISettings() (Settings, error) {
	out := DefaultSettings()
	raw, ok, err := k.st.GetSealedSetting(SettingsKey)
	if err != nil {
		return DefaultSettings(), err
	}
	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return DefaultSettings(), err
		}
	}
	return out.WithKeyFlags(), nil
}

func (k *KernelSettings) SaveAISettings(in Settings, clearKey bool) (Settings, error) {
	cur, err := k.GetAISettings()
	if err != nil {
		return cur, err
	}
	next, err := PrepareSave(cur, in, clearKey)
	if err != nil {
		return cur, err
	}
	if err := k.SyncSaveAISettings(next); err != nil {
		return cur, err
	}
	_ = k.st.RecordSyncChange("preferences", "pref", SettingsKey, false)
	return next.WithKeyFlags(), nil
}

// SyncSaveAISettings stores already-prepared settings without an outbox entry (sync apply path).
func (k *KernelSettings) SyncSaveAISettings(in Settings) error {
	in.HasKey, in.HasASRKey, in.HasTTSKey = false, false, false
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return k.st.SyncPutSealedSetting(SettingsKey, string(raw))
}
