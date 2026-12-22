package ai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/httpx"
)

// Text-to-speech for 听书 through an OpenAI-compatible /audio/speech endpoint, or the Gemini
// API's native speech models (gemini-*-tts) when the base URL points at Gemini. The reader sends
// one or two sentences at a time and plays them back to back, prefetching ahead; clips are kept
// in a small in-memory LRU (a regenerable cache — never persisted or synced) so stepping back a
// sentence or re-listening costs nothing.

// MaxSpeechChars bounds one clip (most hosted endpoints accept up to 4096 characters).
const MaxSpeechChars = 1500

// ErrTTSNotConfigured means no text-to-speech endpoint has been set up.
var ErrTTSNotConfigured = errors.New("还没有配置朗读声音：在「面板设置 → AI 模型 → 朗读（听书）」里填写 OpenAI 兼容的 /audio/speech 接口或 Gemini 接口")

// defaultTTSInstructions asks instruction-following voices (gpt-4o-mini-tts and alike) to read
// like a person rather than an announcer.
const defaultTTSInstructions = "像一位温和、有感染力的真人朗读者，在安静的房间里给朋友读书：语速自然从容，句读处有呼吸般的停顿，" +
	"根据内容自然起伏，对话部分带一点角色语气，疑问句自然上扬；不要播音腔，不要机械平直，也不要过度表演。"

// defaultGeminiStyle is the same idea for Gemini, whose style field wants a short description.
const defaultGeminiStyle = "温和自然，像真人在安静的房间里给朋友读书，语速从容，停顿有呼吸感"

// SpeechRequest is one clip to synthesize.
type SpeechRequest struct {
	Text string `json:"text"`
	// Voice overrides the configured voice (optional).
	Voice string `json:"voice,omitempty"`
}

// TTSConfigured reports whether Speak can be called.
func (s *Service) TTSConfigured() bool {
	cfg, err := s.st.GetAISettings()
	return err == nil && cfg.TTSConfigured()
}

// Speak returns audio (MP3 from OpenAI-compatible endpoints, WAV from Gemini) of req.Text in the configured voice.
func (s *Service) Speak(ctx context.Context, req SpeechRequest) ([]byte, error) {
	cfg, err := s.st.GetAISettings()
	if err != nil {
		return nil, err
	}
	if !cfg.TTSConfigured() {
		return nil, ErrTTSNotConfigured
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, errors.New("没有可朗读的文字")
	}
	if utf8.RuneCountInString(text) > MaxSpeechChars {
		text = string([]rune(text)[:MaxSpeechChars])
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = cfg.TTSVoice
	}
	instructions := cfg.TTSInstructions
	if instructions == "" {
		switch {
		case GeminiNativeTTS(cfg.TTSBaseURL):
			instructions = defaultGeminiStyle
		case strings.Contains(strings.ToLower(cfg.TTSModel), "gpt-4o"):
			instructions = defaultTTSInstructions
		}
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{cfg.TTSBaseURL, cfg.TTSModel, voice, instructions, text}, "\x00")))
	key := hex.EncodeToString(sum[:16])
	if b, ok := s.speechCache().get(key); ok {
		return b, nil
	}

	var audio []byte
	if GeminiNativeTTS(cfg.TTSBaseURL) {
		audio, err = s.speakGemini(ctx, cfg, text, voice, instructions)
	} else {
		audio, err = s.speakOpenAI(ctx, cfg, text, voice, instructions)
	}
	if err != nil {
		return nil, err
	}
	s.speechCache().put(key, audio)
	return audio, nil
}

// speakOpenAI calls an OpenAI-compatible /audio/speech endpoint for MP3.
func (s *Service) speakOpenAI(ctx context.Context, cfg Settings, text, voice, instructions string) ([]byte, error) {
	body := map[string]any{"model": cfg.TTSModel, "input": text, "voice": voice, "response_format": "mp3"}
	if instructions != "" {
		body["instructions"] = instructions
	}
	raw, _ := json.Marshal(body)
	headers := map[string]string{}
	if k := cfg.TTSKey(); k != "" {
		headers["Authorization"] = "Bearer " + k
	}
	audio, ct, err := s.postTTS(ctx, cfg, cfg.TTSBaseURL+"/audio/speech", raw, headers)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/") {
		return nil, fmt.Errorf("朗读服务没有返回音频: %s", clip(string(audio), 300))
	}
	return audio, nil
}

// speakGemini calls the Gemini API's native speech generation (models/{model}:generateContent
// with an AUDIO response modality). Gemini 3.8+ reads the text part verbatim, so the speaking
// style must travel in the part's speechMetadata, never in the text; the older preview models
// have no such field and are steered by the prompt. Replies are WAV (3.8+) or raw 16-bit PCM
// (older), which is wrapped as WAV here.
func (s *Service) speakGemini(ctx context.Context, cfg Settings, text, voice, instructions string) ([]byte, error) {
	base := strings.TrimSuffix(cfg.TTSBaseURL, "/openai")
	model := strings.TrimPrefix(cfg.TTSModel, "models/")
	part := map[string]any{"text": text}
	if instructions != "" {
		if geminiPromptStyled(model) {
			part["text"] = instructions + "\n只朗读下面这段文字，不要读出这段说明：\n" + text
		} else {
			part["speechMetadata"] = map[string]any{"style": instructions}
		}
	}
	body := map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{part}}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": voice}},
			},
		},
	}
	raw, _ := json.Marshal(body)
	headers := map[string]string{}
	if k := cfg.TTSKey(); k != "" {
		headers["x-goog-api-key"] = k
	}
	out, _, err := s.postTTS(ctx, cfg, base+"/models/"+url.PathEscape(model)+":generateContent", raw, headers)
	if err != nil {
		return nil, err
	}
	var res struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback *struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("朗读服务返回的内容无法解析: %s", clip(string(out), 300))
	}
	if res.PromptFeedback != nil && res.PromptFeedback.BlockReason != "" {
		return nil, fmt.Errorf("Gemini 拒绝朗读这段文字（%s）", res.PromptFeedback.BlockReason)
	}
	var pcm []byte
	mime := ""
	for _, c := range res.Candidates {
		for _, p := range c.Content.Parts {
			if p.InlineData == nil || p.InlineData.Data == "" {
				continue
			}
			b, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if err != nil {
				return nil, fmt.Errorf("朗读音频解码失败: %w", err)
			}
			if mime == "" {
				mime = p.InlineData.MimeType
			}
			pcm = append(pcm, b...)
		}
		if len(pcm) == 0 && c.FinishReason != "" && c.FinishReason != "STOP" {
			return nil, fmt.Errorf("Gemini 没有生成音频（%s）", c.FinishReason)
		}
	}
	if len(pcm) == 0 {
		return nil, errors.New("Gemini 没有返回音频：确认模型是 TTS 模型（如 " + DefaultGeminiTTSModel + "）")
	}
	lm := strings.ToLower(mime)
	if audioType(pcm) == "audio/wav" || strings.Contains(lm, "wav") || strings.Contains(lm, "mpeg") || strings.Contains(lm, "mp3") || strings.Contains(lm, "ogg") {
		return pcm, nil // already a container format
	}
	return pcmToWAV(pcm, pcmRate(lm), 1), nil
}

// geminiPromptStyled reports the preview speech models that predate speechMetadata.
func geminiPromptStyled(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "gemini-2.") || strings.HasPrefix(m, "gemini-3.1-")
}

// pcmRate reads the sample rate from a mime type like "audio/L16;codec=pcm;rate=24000".
func pcmRate(mime string) int {
	for _, part := range strings.Split(mime, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && k == "rate" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				return n
			}
		}
	}
	return 24000
}

// pcmToWAV wraps little-endian 16-bit PCM in a WAV header.
func pcmToWAV(pcm []byte, rate, channels int) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	b.WriteString("RIFF")
	_ = binary.Write(&b, le, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, le, uint32(16))
	_ = binary.Write(&b, le, uint16(1)) // PCM
	_ = binary.Write(&b, le, uint16(channels))
	_ = binary.Write(&b, le, uint32(rate))
	_ = binary.Write(&b, le, uint32(rate*channels*2))
	_ = binary.Write(&b, le, uint16(channels*2))
	_ = binary.Write(&b, le, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, le, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

// postTTS posts a JSON request to a speech endpoint and returns the body and its Content-Type,
// mapping HTTP failures to readable errors.
func (s *Service) postTTS(ctx context.Context, cfg Settings, endpoint string, body []byte, headers map[string]string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	hr.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		hr.Header.Set(k, v)
	}
	hc, err := s.httpClientFor(ctx, cfg.ViaProxy)
	if err != nil {
		return nil, "", err
	}
	resp, err := hc.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("连接朗读服务失败: %w", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, "", fmt.Errorf("读取朗读音频失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, "", errors.New("朗读 API Key 无效或没有权限")
		case http.StatusNotFound:
			return nil, "", errors.New("朗读模型不存在或接口地址不对（地址应以 /v1 之类的版本路径结尾）")
		case http.StatusTooManyRequests:
			return nil, "", errors.New("朗读服务限流了，请稍后再试")
		}
		return nil, "", fmt.Errorf("朗读服务返回错误（HTTP %d）: %s", resp.StatusCode, clip(string(out), 300))
	}
	if len(out) == 0 {
		return nil, "", errors.New("朗读服务返回了空音频")
	}
	return out, resp.Header.Get("Content-Type"), nil
}

// audioType names the container of a clip for the browser.
func audioType(b []byte) string {
	switch {
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "audio/wav"
	case len(b) >= 4 && string(b[:4]) == "OggS":
		return "audio/ogg"
	}
	return "audio/mpeg"
}

func (s *Service) speechCache() *lru {
	s.speechOnce.Do(func() { s.speech = newLRU(48 << 20) })
	return s.speech
}

func (s *Service) handleSpeech(w http.ResponseWriter, r *http.Request) {
	var in SpeechRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	audio, err := s.Speak(r.Context(), in)
	if err != nil {
		switch {
		case errors.Is(err, ErrTTSNotConfigured):
			httpx.WriteErr(w, http.StatusPreconditionFailed, err)
		case errors.Is(err, context.Canceled):
			return
		default:
			httpx.WriteErr(w, http.StatusBadGateway, err)
		}
		return
	}
	w.Header().Set("Content-Type", audioType(audio))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(audio)
}
