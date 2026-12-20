package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"

	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yu64n/miniflux-mcp/internal/config"
	"github.com/yu64n/miniflux-mcp/internal/server"
)

const secret = "secret-token"
const feedJSON = `{"id":10,"title":"Blog","site_url":"https://user:secret-pass@site.example","feed_url":"secret-feed","password":"secret-password","cookie":"secret-cookie","category":{"id":1,"title":"Tech"},"crawler":false}`
const entryJSON = `{"id":12,"title":"Article","url":"https://site.example/article","author":"Author","feed_id":10,"feed":` + feedJSON + `,"published_at":"2026-01-02T03:04:05+09:00","status":"unread","content":"secret-excerpt"}`

type fixture struct {
	server *httptest.Server
	logs   bytes.Buffer
}

func setup(t *testing.T, limit int, timeout time.Duration, serve http.HandlerFunc) *fixture {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != secret {
			t.Error("missing API key")
		}
		w.Header().Set("Content-Type", "application/json")
		serve(w, r)
	}))
	t.Cleanup(upstream.Close)
	f := new(fixture)
	s := server.NewMCP()
	cfg := config.Config{Endpoint: upstream.URL, APIKey: secret, Timeout: timeout, MaxLength: limit}
	Register(s, cfg, slog.New(slog.NewJSONHandler(&f.logs, nil)))
	f.server = httptest.NewServer(server.NewHTTP("", s).Handler)
	t.Cleanup(func() {
		f.server.Close()
		if strings.Contains(f.logs.String(), "secret-") || strings.Contains(f.logs.String(), "記事") {
			t.Error("private data in logs")
		}
	})
	return f
}

type rpcResult struct {
	Tools []struct {
		Name        string `json:"name"`
		Annotations struct {
			ReadOnly   bool `json:"readOnlyHint"`
			Idempotent bool `json:"idempotentHint"`
		} `json:"annotations"`
	} `json:"tools"`
	IsError bool `json:"isError"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Data json.RawMessage `json:"structuredContent"`
}

func (f *fixture) request(ctx context.Context, method, name string, args any) (*http.Response, error) {
	params := map[string]any{}
	if name != "" {
		params["name"] = name
		params["arguments"] = args
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	return f.server.Client().Do(req)
}

func (f *fixture) rpc(t *testing.T, name string, args any) rpcResult {
	t.Helper()
	method := "tools/call"
	if name == "" {
		method = "tools/list"
	}
	res, err := f.request(t.Context(), method, name, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("secret-")) {
		t.Fatal("secret in response")
	}
	var msg struct {
		Result *rpcResult `json:"result"`
	}
	if res.StatusCode != 200 || res.Header.Get("Mcp-Session-Id") != "" || json.Unmarshal(b, &msg) != nil || msg.Result == nil {
		t.Fatalf("unexpected response %d: %s", res.StatusCode, b)
	}
	return *msg.Result
}

func call[T any](t *testing.T, f *fixture, name string, args any) T {
	t.Helper()
	res := f.rpc(t, name, args)
	if res.IsError {
		t.Fatalf("%s: %v", name, res.Content)
	}
	var out T
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) fails(t *testing.T, name string, args any, kind string) {
	t.Helper()
	res := f.rpc(t, name, args)
	if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, kind) || res.Data != nil {
		t.Fatalf("expected tool error %q, got %+v", kind, res)
	}
}

func TestTools(t *testing.T) {
	f := setup(t, 100, time.Second, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request", r.URL) })
	tools := f.rpc(t, "", nil).Tools
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
		write := tool.Name == "mark_entries_as_read"
		if tool.Annotations.ReadOnly == write || tool.Annotations.Idempotent != write {
			t.Errorf("%s: bad annotations", tool.Name)
		}
	}
	slices.Sort(names)
	if strings.Join(names, ",") != "get_entry,list_categories,list_entries,list_feeds,mark_entries_as_read" {
		t.Fatal(names)
	}
}

func TestValidation(t *testing.T) {
	f := setup(t, 10, time.Second, func(w http.ResponseWriter, r *http.Request) { t.Errorf("invalid input reached upstream %s", r.URL) })
	for _, ids := range [][]int64{nil, {}, {0}, {-1}, slices.Repeat([]int64{1}, 101)} {
		f.fails(t, "mark_entries_as_read", readInput{ids}, "")
	}
	for _, args := range []string{`{}`, `{"id":0}`, `{"id":1,"max_length":0}`, `{"id":1,"max_length":11}`, `{"id":1,"start_index":-1}`, `{"id":1,"start_index":1}`, `{"id":1,"url":"https://example.org"}`} {
		f.fails(t, "get_entry", json.RawMessage(args), "")
	}
	for _, args := range []string{`{"limit":0}`, `{"limit":101}`, `{"status":"removed"}`, `{"offset":-1}`, `{"feed_id":0}`, `{"published_after":"bad"}`, `{"starred":null}`} {
		f.fails(t, "list_entries", json.RawMessage(args), "")
	}
	f.fails(t, "list_feeds", feedInput{-1}, "")
}

func TestTimeoutAndCancel(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		t.Run(fmt.Sprint("cancel=", cancelRequest), func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			timeout := 100 * time.Millisecond
			if cancelRequest {
				timeout = 3 * time.Second
			}
			f := setup(t, 100, timeout, func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-r.Context().Done()
				close(stopped)
			})
			if cancelRequest {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					select {
					case <-started:
						cancel()
					case <-ctx.Done():
					}
				}()
				resp, err := f.request(ctx, "tools/call", "list_categories", struct{}{})
				if err == nil {
					_ = resp.Body.Close()
					t.Fatal("expected cancellation")
				}
			} else {
				f.fails(t, "list_categories", struct{}{}, "timeout")
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Error("upstream not canceled promptly")
			}
		})
	}
}
