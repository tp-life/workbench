package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
)

func openStore(t *testing.T) *KernelSettings {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return NewKernelSettings(st)
}

func TestSettingsKeepKey(t *testing.T) {
	st := openStore(t)
	s := New(st)
	if s.Configured() {
		t.Fatal("unconfigured by default")
	}
	if _, err := s.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) {}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("want ErrNotConfigured, got %v", err)
	}
	if _, err := st.SaveAISettings(Settings{Provider: "openai", Model: "m", APIKey: "k"}, false); err == nil {
		t.Fatal("openai needs a base URL")
	}
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk-1"}, false); err != nil {
		t.Fatal(err)
	}
	// An empty key keeps the saved one.
	cfg, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-sonnet-5-5"}, false)
	if err != nil || !cfg.HasKey {
		t.Fatalf("%v %+v", err, cfg)
	}
	got, _ := st.GetAISettings()
	if got.APIKey != "sk-1" || got.Model != "claude-sonnet-5-5" || got.Effort != "medium" {
		t.Fatalf("%+v", got)
	}
	cfg, _ = st.SaveAISettings(Settings{Provider: "anthropic", Model: "x"}, true)
	if cfg.HasKey {
		t.Fatal("clear key")
	}
}

func TestOpenAIStream(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", 400)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range []string{"你", "好"} {
			fmt.Fprintf(w, "data: {\"model\":\"deepseek-x\",\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	st := openStore(t)
	if _, err := st.SaveAISettings(Settings{Provider: "openai", BaseURL: srv.URL + "/v1/", Model: "deepseek-chat", APIKey: "k"}, false); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	res, err := New(st).Stream(context.Background(), Request{System: "sys", Messages: []Message{{Role: "user", Content: "q"}, {Role: "assistant", Content: "a"}, {Role: "user", Content: "q2"}}}, func(s string) { got.WriteString(s) })
	if err != nil || got.String() != "你好" || res.Text != "你好" || res.Model != "deepseek-x" {
		t.Fatalf("%v %q %+v", err, got.String(), res)
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["role"] != "system" || body["stream"] != true {
		t.Fatalf("request body: %+v", body)
	}
	// Passing nil onDelta must not panic and still return the aggregated text.
	resNil, err := New(st).Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, nil)
	if err != nil || resNil.Text != "你好" || resNil.Model != "deepseek-x" {
		t.Fatalf("nil onDelta: %v %+v", err, resNil)
	}
}

func TestViaProxyUsesProxyResolver(t *testing.T) {
	st := openStore(t)
	var proxied bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = true
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer proxySrv.Close()

	if _, err := st.SaveAISettings(Settings{
		Provider: "openai",
		BaseURL:  "http://example.invalid/v1",
		Model:    "m1",
		APIKey:   "k",
		ViaProxy: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	svc := New(st)
	// Missing ProxyResolver should fail with a clear Chinese error.
	if _, err := svc.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) {}); err == nil || !strings.Contains(err.Error(), "本机代理") {
		t.Fatalf("expected local proxy error when resolver is nil, got: %v", err)
	}
	// With ProxyResolver configured, requests route through proxySrv.
	svc.ProxyResolver = func(context.Context) (string, error) {
		return strings.TrimPrefix(proxySrv.URL, "http://"), nil
	}
	var out strings.Builder
	res, err := svc.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(s string) { out.WriteString(s) })
	if err != nil {
		t.Fatalf("stream via proxy failed: %v", err)
	}
	if !proxied || out.String() != "ok" || res.Model != "m1" {
		t.Fatalf("unexpected proxy result: proxied=%v out=%q res=%+v", proxied, out.String(), res)
	}
}

func TestUnknownProviderNeedsRegistration(t *testing.T) {
	st := openStore(t)
	if _, err := st.SaveAISettings(Settings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk"}, false); err != nil {
		t.Fatal(err)
	}
	svc := New(st)
	if _, err := svc.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, nil); err == nil || !strings.Contains(err.Error(), "未装配") {
		t.Fatalf("want provider-not-registered error, got %v", err)
	}
	svc.Providers[ProviderAnthropic] = providerFunc(func(_ context.Context, hc *http.Client, cfg Settings, req Request, onDelta func(string)) (Result, error) {
		if hc == nil || cfg.APIKey != "sk" || req.MaxTokens != 32000 {
			t.Fatalf("provider got hc=%v cfg=%+v req=%+v", hc, cfg, req)
		}
		onDelta("ok")
		return Result{Text: "ok", Model: cfg.Model}, nil
	})
	res, err := svc.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}})
	if err != nil || res.Text != "ok" {
		t.Fatalf("%v %+v", err, res)
	}
}

type providerFunc func(context.Context, *http.Client, Settings, Request, func(string)) (Result, error)

func (f providerFunc) Stream(ctx context.Context, hc *http.Client, cfg Settings, req Request, onDelta func(string)) (Result, error) {
	return f(ctx, hc, cfg, req, onDelta)
}

func TestPrepareSyncKeepsLocalKeys(t *testing.T) {
	cur := Settings{APIKey: "local", ASRAPIKey: "asr-local", TTSAPIKey: "tts-local"}
	in := Settings{Provider: "openai", BaseURL: "https://x/v1/", Model: " m ", APIKey: "remote", Effort: "bogus"}
	got := PrepareSync(cur, in, false)
	if got.APIKey != "local" || got.ASRAPIKey != "asr-local" || got.TTSAPIKey != "tts-local" || got.BaseURL != "https://x/v1" || got.Model != "m" || got.Effort != "medium" {
		t.Fatalf("without credentials: %+v", got)
	}
	if got := PrepareSync(cur, in, true); got.APIKey != "remote" {
		t.Fatalf("with credentials: %+v", got)
	}
	if r := (Settings{APIKey: "k", TTSAPIKey: "t"}).Redacted(); r.APIKey != "" || r.TTSAPIKey != "" || !r.HasKey || !r.HasTTSKey {
		t.Fatalf("redacted: %+v", r)
	}
}
