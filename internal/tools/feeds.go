package tools

import (
	"context"
	"net/url"

	miniflux "miniflux.app/v2/client"
)

// Avoid disclosing userinfo embedded in metadata URLs.
func publicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	u.User = nil
	return u.String()
}

type feedInput struct {
	CategoryID int64 `json:"category_id,omitempty" jsonschema:"Limit results to this category ID."`
}

type feed struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	SiteURL        string `json:"site_url"`
	CategoryID     int64  `json:"category_id"`
	CategoryTitle  string `json:"category_title"`
	CrawlerEnabled bool   `json:"crawler_enabled" jsonschema:"Feed setting only. Original content is fetched independently."`
}

type feedList struct {
	Feeds []feed `json:"feeds"`
}

func (a *app) listFeeds(ctx context.Context, in feedInput) (feedList, error) {
	feeds, err := upstream(ctx, a.timeout, func(ctx context.Context) (miniflux.Feeds, error) {
		if in.CategoryID != 0 {
			return a.api.CategoryFeedsContext(ctx, in.CategoryID)
		}
		return a.api.FeedsContext(ctx)
	})
	if err != nil {
		return feedList{}, err
	}
	out := feedList{Feeds: make([]feed, 0, len(feeds))}
	for _, f := range feeds {
		if f == nil || f.ID <= 0 || f.Category == nil || f.Category.ID <= 0 {
			return feedList{}, errUpstream
		}
		out.Feeds = append(out.Feeds, feed{
			ID: f.ID, Title: f.Title, SiteURL: publicURL(f.SiteURL),
			CategoryID: f.Category.ID, CategoryTitle: f.Category.Title,
			CrawlerEnabled: f.Crawler,
		})
	}
	return out, nil
}

type category struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type categoryList struct {
	Categories []category `json:"categories"`
}

func (a *app) listCategories(ctx context.Context, _ struct{}) (categoryList, error) {
	cats, err := upstream(ctx, a.timeout, a.api.CategoriesContext)
	if err != nil {
		return categoryList{}, err
	}
	out := categoryList{Categories: make([]category, 0, len(cats))}
	for _, c := range cats {
		if c == nil || c.ID <= 0 {
			return categoryList{}, errUpstream
		}
		out.Categories = append(out.Categories, category{ID: c.ID, Title: c.Title})
	}
	return out, nil
}
