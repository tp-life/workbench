package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Speech-to-text through an OpenAI-compatible /audio/transcriptions endpoint (Whisper, Groq,
// SiliconFlow, a local faster-whisper server, …). Only called when the user asks for a
// transcript; nothing is transcribed in the background.

// MaxASRBytes is the upload limit most hosted Whisper endpoints accept.
const MaxASRBytes = 25 << 20

// ErrASRNotConfigured means no speech-to-text endpoint has been set up.
var ErrASRNotConfigured = errors.New("还没有配置语音转写：在「面板设置 → AI 模型」里填写语音转写接口（OpenAI 兼容的 /audio/transcriptions）")

// TranscriptSegment is one timed piece of a transcript.
type TranscriptSegment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// ASRConfigured reports whether Transcribe can be called.
func (s *Service) ASRConfigured() bool {
	cfg, err := s.st.GetAISettings()
	return err == nil && cfg.ASRConfigured()
}

// TranscribeFile sends the audio file at path to the configured endpoint.
func (s *Service) TranscribeFile(ctx context.Context, path, lang string) ([]TranscriptSegment, string, error) {
	cfg, err := s.st.GetAISettings()
	if err != nil {
		return nil, "", err
	}
	if !cfg.ASRConfigured() {
		return nil, "", ErrASRNotConfigured
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if st.Size() > MaxASRBytes {
		return nil, "", fmt.Errorf("音频有 %.1f MB，超过转写接口 25 MB 的上限", float64(st.Size())/(1<<20))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", cfg.ASRModel)
	_ = mw.WriteField("response_format", "verbose_json")
	_ = mw.WriteField("timestamp_granularities[]", "segment")
	if lang = strings.TrimSpace(lang); lang != "" {
		_ = mw.WriteField("language", strings.SplitN(lang, "-", 2)[0])
	}
	fw, err := mw.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return nil, "", err
	}
	if _, err := io.Copy(fw, f); err != nil {
		return nil, "", err
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ASRBaseURL+"/audio/transcriptions", &body)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+cfg.ASRKey())
	hc, err := s.httpClientFor(ctx, cfg.ViaProxy)
	if err != nil {
		return nil, "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("连接语音转写服务失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, "", errors.New("语音转写 API Key 无效或没有权限")
		case http.StatusNotFound:
			return nil, "", errors.New("语音转写模型不存在或接口地址不对（地址应以 /v1 之类的版本路径结尾）")
		case http.StatusRequestEntityTooLarge:
			return nil, "", errors.New("音频超过语音转写服务的大小上限")
		}
		return nil, "", fmt.Errorf("语音转写服务返回错误（HTTP %d）: %s", resp.StatusCode, clip(string(raw), 300))
	}
	return parseTranscription(raw)
}

// parseTranscription reads verbose_json ({language, segments[], text}); a plain {text} answer
// becomes one segment.
func parseTranscription(raw []byte) ([]TranscriptSegment, string, error) {
	var out struct {
		Language string              `json:"language"`
		Text     string              `json:"text"`
		Segments []TranscriptSegment `json:"segments"`
		Duration float64             `json:"duration"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "", fmt.Errorf("语音转写结果格式错误: %w", err)
	}
	segs := make([]TranscriptSegment, 0, len(out.Segments))
	for _, sg := range out.Segments {
		if t := strings.TrimSpace(sg.Text); t != "" {
			segs = append(segs, TranscriptSegment{Start: sg.Start, End: sg.End, Text: t})
		}
	}
	if len(segs) == 0 && strings.TrimSpace(out.Text) != "" {
		segs = append(segs, TranscriptSegment{Start: 0, End: out.Duration, Text: strings.TrimSpace(out.Text)})
	}
	return segs, languageCode(out.Language), nil
}

// languageCode maps Whisper's language names ("chinese", "english") to short codes.
func languageCode(l string) string {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "chinese", "zh", "mandarin":
		return "zh"
	case "english", "en":
		return "en"
	case "japanese", "ja":
		return "ja"
	case "korean", "ko":
		return "ko"
	}
	if len(l) <= 5 {
		return strings.ToLower(l)
	}
	return ""
}
