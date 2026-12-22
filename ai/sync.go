package ai

// SyncPayload is the wire shape of the "ai" preference (field order is part of the format: the
// payload bytes are json.Marshal of this struct). API keys travel only with sync_credentials on.
type SyncPayload struct {
	Provider   string `json:"provider"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	ViaProxy   bool   `json:"via_proxy,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
	HasSecrets bool   `json:"has_secrets,omitempty"`
	// Speech-to-text endpoint (the key only with sync_credentials, like APIKey).
	ASRBaseURL string `json:"asr_base_url,omitempty"`
	ASRModel   string `json:"asr_model,omitempty"`
	ASRAPIKey  string `json:"asr_api_key,omitempty"`
	// Text-to-speech endpoint (the key only with sync_credentials, like APIKey).
	TTSBaseURL      string `json:"tts_base_url,omitempty"`
	TTSModel        string `json:"tts_model,omitempty"`
	TTSVoice        string `json:"tts_voice,omitempty"`
	TTSInstructions string `json:"tts_instructions,omitempty"`
	TTSAPIKey       string `json:"tts_api_key,omitempty"`
}

// ToSyncPayload converts stored settings to the wire shape.
func ToSyncPayload(c Settings, includeCredentials bool) SyncPayload {
	p := SyncPayload{
		Provider: c.Provider, BaseURL: c.BaseURL, Model: c.Model, Effort: c.Effort, ViaProxy: c.ViaProxy,
		ASRBaseURL: c.ASRBaseURL, ASRModel: c.ASRModel,
		TTSBaseURL: c.TTSBaseURL, TTSModel: c.TTSModel, TTSVoice: c.TTSVoice, TTSInstructions: c.TTSInstructions,
	}
	if includeCredentials {
		p.APIKey, p.ASRAPIKey, p.TTSAPIKey = c.APIKey, c.ASRAPIKey, c.TTSAPIKey
		p.HasSecrets = true
	}
	return p
}

// Settings converts the wire shape back (keys as sent; PrepareSync decides whether they apply).
func (p SyncPayload) Settings() Settings {
	return Settings{
		Provider: p.Provider, BaseURL: p.BaseURL, Model: p.Model, Effort: p.Effort, ViaProxy: p.ViaProxy, APIKey: p.APIKey,
		ASRBaseURL: p.ASRBaseURL, ASRModel: p.ASRModel, ASRAPIKey: p.ASRAPIKey,
		TTSBaseURL: p.TTSBaseURL, TTSModel: p.TTSModel, TTSVoice: p.TTSVoice, TTSInstructions: p.TTSInstructions, TTSAPIKey: p.TTSAPIKey,
	}
}
