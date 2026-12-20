package tools

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestFeedsAndCategories(t *testing.T) {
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
