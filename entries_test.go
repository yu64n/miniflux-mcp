package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOriginalContent(t *testing.T) {
	const limit = 100
	text := strings.Repeat("記事🙂あ", 100)
	var fetched, metadata atomic.Int32
	f := setup(t, limit, time.Second, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/entries/12":
			n := metadata.Add(1)
			stored := "secret-excerpt"
			if n > 1 {
				stored = strings.Repeat(stored, 500)
			}
			_, _ = fmt.Fprint(w, strings.Replace(entryJSON, "secret-excerpt", stored, 1))
		case "GET /v1/entries/12/fetch-content":
			if q := r.URL.Query(); q.Has("update_content") && q.Get("update_content") != "false" {
				t.Error("unexpected write")
			}
			n := fetched.Add(1)
			if n != metadata.Load() {
				t.Error("expected metadata before each fetch")
			}
			body := text
			if n > 4 {
				body += "編集"
			}
			_, _ = fmt.Fprintf(w, `{"content":"<script>secret-script</script><style>secret-style</style><p>%s</p>"}`, body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	var joined strings.Builder
	args := getInput{ID: 12}
	for i := 1; i <= 4; i++ {
		part := call[article](t, f, "get_entry", args)
		if fetched.Load() != int32(i) || part.ID != 12 || part.TotalLength != 400 || part.Version != version || len([]rune(part.Content)) != limit {
			t.Fatalf("unexpected part %+v", part)
		}
		joined.WriteString(part.Content)
		if i == 4 {
			if part.NextIndex != nil {
				t.Fatal("expected null at exact boundary")
			}
			break
		}
		if part.NextIndex == nil || *part.NextIndex != i*limit {
			t.Fatal(part)
		}
		args.Start = *part.NextIndex
		args.Version = part.Version
	}
	if joined.String() != text {
		t.Error("Unicode round trip failed")
	}
	f.fails(t, "get_entry", args, "content_changed")
	args.Start = 402
	args.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(text+"編集")))
	f.fails(t, "get_entry", args, "invalid_input")
	args.Start = 0
	args.MaxLength = 3
	if got := call[article](t, f, "get_entry", args); got.Content != "記事🙂" {
		t.Fatal(got)
	}
}

func TestMarkdown(t *testing.T) {
	f := setup(t, 1000, time.Second, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/entries/12" {
			_, _ = fmt.Fprint(w, entryJSON)
			return
		}
		_, _ = fmt.Fprint(w, `{"content":"<h2>Example</h2><ul><li><a href='https://example.org'>link</a></li></ul><pre><code>var x = 1</code></pre><table><tr><th>Head</th></tr><tr><td>Cell</td></tr></table>"}`)
	})
	md := call[article](t, f, "get_entry", getInput{ID: 12}).Content
	for _, part := range []string{"## Example", "[link](https://example.org)", "```", "var x = 1", "|", "Cell"} {
		if !strings.Contains(md, part) {
			t.Errorf("missing %q in %q", part, md)
		}
	}
}

func TestEntryFailures(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, kind string
	}{
		{401, "", "upstream_auth_failed"}, {404, "", "entry_not_found"},
		{500, `{"error_message":"secret-response"}`, "fetch_failed"},
		{200, `{"content":"<script>x</script>"}`, "empty_content"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			f := setup(t, 50, time.Second, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/entries/12" && tc.status != 401 && tc.status != 404 {
					_, _ = fmt.Fprint(w, entryJSON)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			})
			f.fails(t, "get_entry", getInput{ID: 12}, tc.kind)
		})
	}
}

func TestMarkRead(t *testing.T) {
	var calls atomic.Int32
	f := setup(t, 100, time.Second, func(w http.ResponseWriter, r *http.Request) {
		var update struct {
			IDs    []int64 `json:"entry_ids"`
			Status string  `json:"status"`
		}
		if r.Method != "PUT" || r.URL.Path != "/v1/entries" || json.NewDecoder(r.Body).Decode(&update) != nil || !slices.Equal(update.IDs, []int64{22, 12, 9223372036854775807}) || update.Status != "read" {
			t.Errorf("unexpected update %+v", update)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(500)
		_, _ = fmt.Fprint(w, `{"error_message":"secret-update"}`)
	})
	args := readInput{[]int64{22, 12, 22, 9223372036854775807}}
	result := call[readResult](t, f, "mark_entries_as_read", args)
	if !result.Success || !slices.Equal(result.IDs, []int64{22, 12, 9223372036854775807}) {
		t.Fatal(result)
	}
	f.fails(t, "mark_entries_as_read", args, "upstream_error")
	if calls.Load() != 2 {
		t.Fatal("wrong batch count")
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
