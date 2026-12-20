package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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
	f.server = httptest.NewServer(handler(config{endpoint: upstream.URL, key: secret, timeout: timeout, maxLength: limit}, slog.New(slog.NewJSONHandler(&f.logs, nil))))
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
	f := setup(t, 100, time.Second, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/categories":
			_, _ = fmt.Fprint(w, `[{"id":1,"title":"Tech","other":"secret-field"}]`)
		case "GET /v1/feeds":
			_, _ = fmt.Fprint(w, "[]")
		case "GET /v1/categories/1/feeds":
			_, _ = fmt.Fprint(w, "["+feedJSON+"]")
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	})
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := f.server.Client().Get(f.server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(path, resp.Status)
		}
	}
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
	if got := call[categoryList](t, f, "list_categories", struct{}{}); !reflect.DeepEqual(got.Categories, []category{{1, "Tech"}}) {
		t.Fatal(got)
	}
	if got := call[feedList](t, f, "list_feeds", feedInput{}); got.Feeds == nil || len(got.Feeds) != 0 {
		t.Fatal(got)
	}
	if got := call[feedList](t, f, "list_feeds", feedInput{1}); !reflect.DeepEqual(got.Feeds, []feed{{10, "Blog", "https://site.example", 1, "Tech", false}}) {
		t.Fatal(got)
	}
}

func TestListEntries(t *testing.T) {
	f := setup(t, 100, time.Second, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/v1/entries" || q.Get("order") != "id" || q.Get("direction") != "asc" {
			t.Errorf("unexpected request %s", r.URL)
		}
		if q.Get("limit") == "100" {
			if q.Get("status") != "unread" || q.Get("offset") != "0" || q.Has("starred") || len(q) != 5 {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"total":0,"entries":[]}`)
			return
		}
		if q.Get("limit") != "1" || q.Get("feed_id") != "10" || q.Get("category_id") != "1" || q.Get("starred") != "false" || q.Get("search") != "記事 & Go" || q.Get("published_after") != "1" || q.Get("published_before") != "3" || !slices.Equal(q["status"], []string{"read", "unread"}) {
			t.Error(q)
		}
		_, _ = fmt.Fprint(w, `{"total":2,"entries":[`+entryJSON+`]}`)
	})
	empty := call[entryPage](t, f, "list_entries", listInput{})
	if empty.Total != 0 || empty.NextOffset != nil || empty.Entries == nil || len(empty.Entries) != 0 {
		t.Fatal(empty)
	}
	args := listInput{Status: "all", FeedID: 10, CategoryID: 1, Starred: new(false), Query: "記事 & Go", PublishedAfter: "1970-01-01T09:00:01+09:00", PublishedBefore: "1970-01-01T00:00:03Z", Limit: 1}
	page := call[entryPage](t, f, "list_entries", args)
	if page.Total != 2 || page.NextOffset == nil || *page.NextOffset != 1 || len(page.Entries) != 1 || page.Entries[0].ID != 12 || page.Entries[0].CategoryTitle != "Tech" {
		t.Fatal(page)
	}
	args.Offset = 1
	if p := call[entryPage](t, f, "list_entries", args); p.NextOffset != nil {
		t.Fatal(p)
	}
	args.PublishedBefore = args.PublishedAfter
	f.fails(t, "list_entries", args, "invalid_period")
}
