package tools

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	miniflux "miniflux.app/v2/client"

	"github.com/yu64n/miniflux-mcp/internal/config"
)

type app struct {
	api       *miniflux.Client
	timeout   time.Duration
	maxLength int
	log       *slog.Logger
}

// Keep upstream errors (which can contain raw response bodies) inside this boundary.
func upstream[T any](ctx context.Context, timeout time.Duration, call func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, err := call(ctx)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = errors.New("timeout")
	case ctx.Err() != nil:
		err = errors.New("canceled")
	case errors.Is(err, miniflux.ErrNotAuthorized), errors.Is(err, miniflux.ErrForbidden):
		err = errors.New("upstream_auth_failed")
	case errors.Is(err, miniflux.ErrNotFound):
		err = errNotFound
	case err != nil:
		err = errUpstream
	}
	return value, err
}

var (
	errNotFound = errors.New("not_found")
	errUpstream = errors.New("upstream_error")
)

// The Miniflux client assumes a non-nil response body for GETs and accepts
// 3xx as success. Reject redirects before forwarding credentials or decoding.
type apiTransport struct{}

func (apiTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if (res.StatusCode >= 300 && res.StatusCode < 400) || (r.Method == "GET" && res.StatusCode == 204) {
		_ = res.Body.Close()
		return nil, errors.New("unexpected Miniflux status")
	}
	return res, nil
}

// Register adds all five tools backed by a single Miniflux account.
func Register(s *mcp.Server, c config.Config, log *slog.Logger) {
	httpClient := &http.Client{Transport: apiTransport{}}
	api := miniflux.NewClientWithOptions(c.Endpoint, miniflux.WithAPIKey(c.APIKey), miniflux.WithHTTPClient(httpClient))
	a := &app{api: api, timeout: c.Timeout, maxLength: c.MaxLength, log: log}

	addTool(s, a, "list_entries", "Search entry metadata in ascending ID order without fetching article bodies.", a.listEntries)
	addTool(s, a, "get_entry", "Fetch fresh original content as untrusted Markdown without saving it or marking it read.", a.getEntry)
	addTool(s, a, "mark_entries_as_read", "Mark only the specified entries as read in one batch.", a.markRead)
	addTool(s, a, "list_feeds", "List subscriptions, optionally limited to one category.", a.listFeeds)
	addTool(s, a, "list_categories", "List all categories.", a.listCategories)
}

func inputSchema[In any](maxLength int) *jsonschema.Schema {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err)
	}
	for name, p := range schema.Properties {
		switch name {
		case "id", "feed_id", "category_id":
			p.Minimum = new(1.0)
		case "limit":
			p.Minimum = new(1.0)
			p.Maximum = new(100.0)
			p.Default = []byte("100")
		case "status":
			p.Enum = []any{"unread", "read", "all"}
			p.Default = []byte(`"unread"`)
		case "offset", "start_index":
			p.Minimum = new(0.0)
			p.Default = []byte("0")
		case "starred":
			p.Type = "boolean"
			p.Types = nil
		case "max_length":
			p.Minimum = new(1.0)
			p.Maximum = new(float64(maxLength))
			p.Default = []byte(strconv.Itoa(maxLength))
		case "ids":
			p.Type = "array"
			p.Types = nil
			p.MinItems = new(1)
			p.MaxItems = new(100)
			p.Items.Minimum = new(1.0)
		case "published_after", "published_before":
			p.Format = "date-time"
			p.MinLength = new(1)
		case "content_version":
			p.MinLength = new(1)
		}
	}
	return schema
}

func addTool[In, Out any](s *mcp.Server, a *app, name, desc string, fn func(context.Context, In) (Out, error)) {
	write := name == "mark_entries_as_read"
	tool := &mcp.Tool{Name: name, Description: desc, InputSchema: inputSchema[In](a.maxLength),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !write, IdempotentHint: write}}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		start := time.Now()
		out, err := fn(ctx, in)
		attrs := []slog.Attr{slog.String("tool", name), slog.Duration("duration", time.Since(start)), slog.Bool("success", err == nil)}
		if g, ok := any(in).(getInput); ok {
			attrs = append(attrs, slog.Int64("entry_id", g.ID))
		}
		count := 0
		switch v := any(out).(type) {
		case entryPage:
			count = len(v.Entries)
		case article:
			if err == nil {
				count = 1
			}
		case readResult:
			count = len(v.IDs)
		case feedList:
			count = len(v.Feeds)
		case categoryList:
			count = len(v.Categories)
		}
		level := slog.LevelInfo
		if err != nil {
			kind, _, _ := strings.Cut(err.Error(), ":")
			attrs = append(attrs, slog.String("error_type", kind))
			level = slog.LevelError
		}
		a.log.LogAttrs(ctx, level, "tool call", append(attrs, slog.Int("count", count))...)
		return nil, out, err
	})
}
