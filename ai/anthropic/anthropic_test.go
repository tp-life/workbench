package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
)

func openStore(t *testing.T) *ai.KernelSettings {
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
	return ai.NewKernelSettings(st)
}

func newSvc(st ai.SettingsStore) *ai.Service {
	svc := ai.New(st)
	Register(svc)
	return svc
}

func TestAnthropicStream(t *testing.T) {
	var body map[string]any
	var beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if !strings.HasSuffix(r.URL.Path, "/v1/messages") || key != "sk-test" {
			http.Error(w, `{"type":"error","error":{"type":"authentication_error","message":"bad"}}`, 401)
			return
		}
		beta = r.Header.Get("Anthropic-Beta")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"连接"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"正常"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range events {
			var typ struct{ Type string }
			_ = json.Unmarshal([]byte(e), &typ)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ.Type, e)
		}
	}))
	defer srv.Close()
	st := openStore(t)
	if _, err := st.SaveAISettings(ai.Settings{Provider: "anthropic", BaseURL: srv.URL, Model: "claude-opus-5-5", APIKey: "sk-test", Effort: "low"}, false); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	res, err := newSvc(st).Stream(context.Background(), ai.Request{System: "sys", Messages: []ai.Message{{Role: "user", Content: "q"}}}, func(s string) { got.WriteString(s) })
	if err != nil || got.String() != "连接正常" || res.Model != "claude-opus-5-5" {
		t.Fatalf("%v %q %+v", err, got.String(), res)
	}
	oc, _ := body["output_config"].(map[string]any)
	if body["model"] != "claude-opus-5-5" || oc["effort"] != "low" || body["stream"] != true || body["thinking"] != nil {
		t.Fatalf("request body: %+v", body)
	}
	// A custom base URL (proxy) does not get the server-side fallback beta.
	if strings.Contains(beta, "fallback") || body["fallbacks"] != nil {
		t.Fatalf("fallbacks sent to a custom endpoint: %q %+v", beta, body["fallbacks"])
	}
	// Passing nil onDelta must not panic and still return the aggregated text.
	resNil, err := newSvc(st).Stream(context.Background(), ai.Request{Messages: []ai.Message{{Role: "user", Content: "q"}}}, nil)
	if err != nil || resNil.Text != "连接正常" || resNil.Model != "claude-opus-5-5" {
		t.Fatalf("nil onDelta: %v %+v", err, resNil)
	}

	// Errors are reported in Chinese.
	_, _ = st.SaveAISettings(ai.Settings{Provider: "anthropic", BaseURL: srv.URL, Model: "claude-opus-5-5", APIKey: "wrong"}, false)
	if _, err := newSvc(st).Stream(context.Background(), ai.Request{Messages: []ai.Message{{Role: "user", Content: "q"}}}, func(string) {}); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("auth error: %v", err)
	}
}
