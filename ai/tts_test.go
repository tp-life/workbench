package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSpeakOpenAICompatible(t *testing.T) {
	st := openStore(t)
	svc := New(st)
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "你好"}); !errors.Is(err, ErrTTSNotConfigured) {
		t.Fatalf("want not configured, got %v", err)
	}
	calls := 0
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3fake-mp3"))
	}))
	defer srv.Close()
	// No TTS key: the model's key is reused; model and voice get defaults.
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk-main", TTSBaseURL: srv.URL + "/v1/"}, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := st.GetAISettings()
	if cfg.TTSModel != "gpt-4o-mini-tts" || cfg.TTSVoice != "coral" || !cfg.TTSConfigured() {
		t.Fatalf("defaults: %+v", cfg)
	}
	b, err := svc.Speak(context.Background(), SpeechRequest{Text: "  第一句。第二句？ "})
	if err != nil || string(b) != "ID3fake-mp3" {
		t.Fatalf("speak: %q %v", b, err)
	}
	if auth != "Bearer sk-main" || got["input"] != "第一句。第二句？" || got["voice"] != "coral" || got["response_format"] != "mp3" {
		t.Fatalf("request: auth=%q body=%v", auth, got)
	}
	if s, _ := got["instructions"].(string); s == "" {
		t.Fatal("gpt-4o voices should get the natural-reading instructions")
	}
	// Same text again comes from the clip cache.
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "第一句。第二句？"}); err != nil || calls != 1 {
		t.Fatalf("cache: calls=%d err=%v", calls, err)
	}
	// A local server with its own model: no instructions unless set, own key wins.
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", TTSBaseURL: srv.URL + "/v1", TTSModel: "kokoro", TTSVoice: "zf_xiaobei", TTSAPIKey: "tts-k"}, false); err != nil {
		t.Fatal(err)
	}
	got = nil
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "另一句"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["instructions"]; ok || got["model"] != "kokoro" || auth != "Bearer tts-k" {
		t.Fatalf("local: auth=%q body=%v", auth, got)
	}
	// The settings response never carries the key.
	cfg, _ = st.GetAISettings()
	if !cfg.HasTTSKey || cfg.TTSAPIKey != "tts-k" {
		t.Fatalf("key kept: %+v", cfg)
	}
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", TTSBaseURL: "ftp://x"}, false); err == nil {
		t.Fatal("bad scheme accepted")
	}
}

func TestSpeakGeminiNative(t *testing.T) {
	st := openStore(t)
	svc := New(st)
	var got map[string]any
	var key, path string
	mime := "audio/L16;codec=pcm;rate=24000"
	pcm := []byte{1, 0, 2, 0, 3, 0, 4, 0}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.Path, r.Header.Get("x-goog-api-key")
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{
			"content":      map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": base64.StdEncoding.EncodeToString(pcm)}}}},
			"finishReason": "STOP",
		}}})
	}))
	defer srv.Close()
	// A /v1beta base selects the native API; model and voice default to Gemini's.
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", TTSBaseURL: srv.URL + "/v1beta/", TTSAPIKey: "g-key"}, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := st.GetAISettings()
	if cfg.TTSModel != DefaultGeminiTTSModel || cfg.TTSVoice != "Kore" {
		t.Fatalf("defaults: %+v", cfg)
	}
	b, err := svc.Speak(context.Background(), SpeechRequest{Text: "你好，世界。"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1beta/models/"+DefaultGeminiTTSModel+":generateContent" || key != "g-key" {
		t.Fatalf("request: path=%q key=%q", path, key)
	}
	gc, _ := got["generationConfig"].(map[string]any)
	if mods, _ := gc["responseModalities"].([]any); len(mods) != 1 || mods[0] != "AUDIO" {
		t.Fatalf("generationConfig: %v", gc)
	}
	voice := gc["speechConfig"].(map[string]any)["voiceConfig"].(map[string]any)["prebuiltVoiceConfig"].(map[string]any)["voiceName"]
	if voice != "Kore" {
		t.Fatalf("voice: %v", voice)
	}
	part := func() map[string]any {
		return got["contents"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)
	}
	// 3.8 reads the text verbatim: the style must never be part of it.
	if p := part(); p["text"] != "你好，世界。" || p["speechMetadata"].(map[string]any)["style"] != defaultGeminiStyle {
		t.Fatalf("part: %v", p)
	}
	if audioType(b) != "audio/wav" || len(b) != 44+len(pcm) || binary.LittleEndian.Uint32(b[24:28]) != 24000 || !bytes.Equal(b[44:], pcm) {
		t.Fatalf("wav: %v", b)
	}
	// 3.8 answers with a complete WAV, which must not be wrapped again; a custom style stays
	// out of the text as well.
	wav := b
	pcm, mime = wav, "audio/wav"
	cfg.TTSInstructions = "低沉缓慢"
	if _, err := st.SaveAISettings(cfg, false); err != nil {
		t.Fatal(err)
	}
	if b, err = svc.Speak(context.Background(), SpeechRequest{Text: "第二句。"}); err != nil || !bytes.Equal(b, wav) {
		t.Fatalf("wav passthrough: %v %v", b, err)
	}
	if p := part(); p["text"] != "第二句。" || p["speechMetadata"].(map[string]any)["style"] != "低沉缓慢" {
		t.Fatalf("custom style part: %v", p)
	}
	// Older preview models have no speechMetadata and take the style in the prompt.
	cfg.TTSModel = "gemini-2.5-pro-preview-tts"
	if _, err := st.SaveAISettings(cfg, false); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Speak(context.Background(), SpeechRequest{Text: "第三句。"}); err != nil {
		t.Fatal(err)
	}
	if p := part(); p["speechMetadata"] != nil || !strings.HasPrefix(p["text"].(string), "低沉缓慢") {
		t.Fatalf("legacy part: %v", p)
	}
	if !GeminiNativeTTS("https://generativelanguage.googleapis.com/v1beta") || GeminiNativeTTS("https://api.openai.com/v1") {
		t.Fatal("endpoint detection")
	}
}
