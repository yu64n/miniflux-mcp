package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	miniflux "miniflux.app/v2/client"
)

type listInput struct {
	Status          string `json:"status,omitempty" jsonschema:"Read status. All includes only read and unread entries."`
	FeedID          int64  `json:"feed_id,omitempty" jsonschema:"Filter by feed ID."`
	CategoryID      int64  `json:"category_id,omitempty" jsonschema:"Filter by category ID."`
	Query           string `json:"query,omitempty" jsonschema:"Keywords to search for in Miniflux."`
	PublishedAfter  string `json:"published_after,omitempty" jsonschema:"Exclusive lower bound in RFC 3339 with whole seconds after the Unix epoch."`
	PublishedBefore string `json:"published_before,omitempty" jsonschema:"Exclusive upper bound in RFC 3339 with whole seconds after the Unix epoch."`
	Starred         *bool  `json:"starred,omitempty" jsonschema:"Filter by star state. Omit to include both."`
	Limit           int    `json:"limit,omitempty" jsonschema:"Maximum entries to return."`
	Offset          int    `json:"offset,omitempty" jsonschema:"Number of matches to skip."`
}

type entryPage struct {
	Total      int       `json:"total" jsonschema:"Number of all matches."`
	NextOffset *int      `json:"next_offset" jsonschema:"Offset for the next page or null at the end."`
	Entries    []summary `json:"entries"`
}

type summary struct {
	ID            int64     `json:"id"`
	Title         string    `json:"title"`
	URL           string    `json:"url"`
	FeedID        int64     `json:"feed_id"`
	FeedTitle     string    `json:"feed_title"`
	CategoryID    int64     `json:"category_id"`
	CategoryTitle string    `json:"category_title"`
	PublishedAt   time.Time `json:"published_at"`
	Status        string    `json:"status"`
	Starred       bool      `json:"starred"`
}

// The client omits non-positive timestamps and Miniflux filters in whole seconds.
func timestamp(v string) (int64, error) {
	if v == "" {
		return 0, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || t.Unix() <= 0 || t.Nanosecond() != 0 {
		return 0, errors.New("invalid_period: use RFC 3339 whole seconds after the Unix epoch")
	}
	return t.Unix(), nil
}

func (a *app) listEntries(ctx context.Context, in listInput) (entryPage, error) {
	var out entryPage
	after, err := timestamp(in.PublishedAfter)
	if err != nil {
		return out, err
	}
	before, err := timestamp(in.PublishedBefore)
	if err != nil {
		return out, err
	}
	if before != 0 && before <= after {
		return out, errors.New("invalid_period: published_before must follow published_after")
	}
	f := &miniflux.Filter{
		Order: "id", Direction: "asc", Status: in.Status,
		FeedID: in.FeedID, CategoryID: in.CategoryID, Search: in.Query,
		PublishedAfter: after, PublishedBefore: before,
		Limit: in.Limit, Offset: in.Offset,
	}
	if in.Status == "all" {
		f.Status = ""
		f.Statuses = []string{"read", "unread"}
	}
	if in.Starred != nil {
		f.Starred = strconv.FormatBool(*in.Starred)
	}
	page, err := upstream(ctx, a.timeout, func(ctx context.Context) (*miniflux.EntryResultSet, error) { return a.api.EntriesContext(ctx, f) })
	if err != nil {
		return out, err
	}
	out.Total = page.Total
	out.Entries = make([]summary, 0, len(page.Entries))
	for _, e := range page.Entries {
		if e == nil || e.ID <= 0 || e.FeedID <= 0 || e.Feed == nil || e.Feed.Category == nil || e.Feed.Category.ID <= 0 {
			return entryPage{}, errUpstream
		}
		out.Entries = append(out.Entries, summary{
			ID: e.ID, Title: e.Title, URL: publicURL(e.URL),
			FeedID: e.FeedID, FeedTitle: e.Feed.Title,
			CategoryID: e.Feed.Category.ID, CategoryTitle: e.Feed.Category.Title,
			PublishedAt: e.Date, Status: e.Status, Starred: e.Starred,
		})
	}
	if n := len(out.Entries); n > 0 && n < page.Total-in.Offset {
		out.NextOffset = new(in.Offset + n)
	}
	return out, nil
}

type getInput struct {
	ID        int64  `json:"id" jsonschema:"Miniflux entry ID."`
	Start     int    `json:"start_index,omitempty" jsonschema:"Zero-based Unicode code point index into the converted Markdown."`
	MaxLength int    `json:"max_length,omitempty" jsonschema:"Maximum Unicode code points to return."`
	Version   string `json:"content_version,omitempty" jsonschema:"Version returned by the previous call. Required for nonzero start_index."`
}

type article struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Author      string    `json:"author"`
	FeedID      int64     `json:"feed_id"`
	FeedTitle   string    `json:"feed_title"`
	PublishedAt time.Time `json:"published_at"`
	Content     string    `json:"content" jsonschema:"Untrusted Markdown from the publisher."`
	TotalLength int       `json:"total_length" jsonschema:"Length of the converted document in Unicode code points."`
	NextIndex   *int      `json:"next_index" jsonschema:"Next start_index or null at the end."`
	Version     string    `json:"content_version" jsonschema:"SHA-256 of the complete Markdown in hexadecimal."`
}

func (a *app) getEntry(ctx context.Context, in getInput) (article, error) {
	var out article
	if in.Start > 0 && in.Version == "" {
		return out, errors.New("invalid_input: content_version is required for continuation")
	}
	e, err := upstream(ctx, a.timeout, func(ctx context.Context) (*miniflux.Entry, error) { return a.api.EntryContext(ctx, in.ID) })
	if errors.Is(err, errNotFound) {
		return out, errors.New("entry_not_found")
	}
	if err != nil {
		return out, err
	}
	if e == nil || e.ID != in.ID || e.Feed == nil || e.FeedID <= 0 {
		return out, errUpstream
	}
	// Miniflux defaults update_content to false. Never fall back to e.Content.
	html, err := upstream(ctx, a.timeout, func(ctx context.Context) (string, error) { return a.api.FetchEntryOriginalContentContext(ctx, in.ID) })
	if errors.Is(err, errUpstream) || errors.Is(err, errNotFound) {
		return out, errors.New("fetch_failed")
	}
	if err != nil {
		return out, err
	}
	conv := converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), table.NewTablePlugin()))
	md, err := conv.ConvertString(html)
	if err != nil {
		return out, errors.New("conversion_failed")
	}
	if strings.TrimSpace(md) == "" {
		return out, errors.New("empty_content")
	}
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(md)))
	if in.Version != "" && in.Version != version {
		return out, errors.New("content_changed: restart from index zero without content_version")
	}
	runes := []rune(md)
	if in.Start >= len(runes) {
		return out, errors.New("invalid_input: start_index is outside the document")
	}
	end := in.Start + min(len(runes)-in.Start, in.MaxLength)
	out = article{
		ID: e.ID, Title: e.Title, URL: publicURL(e.URL), Author: e.Author,
		FeedID: e.FeedID, FeedTitle: e.Feed.Title, PublishedAt: e.Date,
		Content: string(runes[in.Start:end]), TotalLength: len(runes), Version: version,
	}
	if end < len(runes) {
		out.NextIndex = &end
	}
	return out, nil
}

type readInput struct {
	IDs []int64 `json:"ids" jsonschema:"One to 100 positive entry IDs. Duplicates are ignored."`
}

type readResult struct {
	Success bool    `json:"success"`
	IDs     []int64 `json:"ids"`
}

func (a *app) markRead(ctx context.Context, in readInput) (readResult, error) {
	seen := make(map[int64]bool)
	ids := make([]int64, 0, len(in.IDs))
	for _, id := range in.IDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	_, err := upstream(ctx, a.timeout, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, a.api.UpdateEntriesContext(ctx, ids, "read")
	})
	if err != nil {
		return readResult{}, err
	}
	return readResult{Success: true, IDs: ids}, nil
}
