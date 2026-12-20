package tools

import (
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
