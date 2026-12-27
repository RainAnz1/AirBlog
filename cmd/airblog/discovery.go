package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func (a *app) discoveryEnabled() bool {
	return a.config.siteURL != "" && a.turnstile.active == nil
}

func (a *app) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	if !a.discoveryEnabled() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "Sitemap: %s/sitemap.xml\n", a.config.siteURL)
}

// A schedule can go live without any database write. Revalidate against the
// actual XML, including the configured site identity, rather than updated_at.
func (a *app) serveXML(w http.ResponseWriter, r *http.Request, contentType string, document any) {
	var body bytes.Buffer
	body.WriteString(xml.Header)
	if err := xml.NewEncoder(&body).Encode(document); err != nil {
		a.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", contentType+"; charset=utf-8")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body.Bytes())))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body.Bytes()))
}

type rssFeed struct {
	XMLName     xml.Name  `xml:"rss"`
	Version     string    `xml:"version,attr"`
	Title       string    `xml:"channel>title"`
	Link        string    `xml:"channel>link"`
	Description string    `xml:"channel>description"`
	Items       []rssItem `xml:"channel>item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description,omitempty"`
	PubDate     string `xml:"pubDate"`
	GUID        struct {
		IsPermaLink bool   `xml:"isPermaLink,attr"`
		Value       string `xml:",chardata"`
	} `xml:"guid"`
}

func (a *app) feed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	if !a.discoveryEnabled() {
		http.NotFound(w, r)
		return
	}
	posts, _, err := a.listPosts(r.Context(), 1, postFilter{Public: true})
	if err != nil {
		a.internalError(w, err)
		return
	}
	cfg := a.config
	feed := rssFeed{Version: "2.0", Title: cfg.siteName, Link: cfg.siteURL + "/", Description: cfg.siteDescription}
	if feed.Description == "" {
		feed.Description = feed.Title
	}
	for _, p := range posts[:min(20, len(posts))] {
		p.summarize(false)
		item := rssItem{
			Title: p.Title, Link: cfg.siteURL + "/posts/" + url.PathEscape(p.Slug),
			// RSS readers may render the description as HTML after decoding
			// the XML. Keep literal tags in code and prose visible as text.
			Description: html.EscapeString(p.Excerpt), PubDate: p.PublishAt.Format(time.RFC1123Z),
		}
		// An opaque GUID survives changes to the article's title and slug.
		item.GUID.Value = cfg.siteURL + "/#post-" + strconv.FormatInt(p.ID, 10)
		feed.Items = append(feed.Items, item)
	}
	a.serveXML(w, r, "application/rss+xml", feed)
}

const (
	sitemapPageSize = 1000
	maxSitemapPages = 50000
)

type sitemapEntry struct {
	Location string `xml:"loc"`
	Modified string `xml:"lastmod,omitempty"`
}

type sitemapIndex struct {
	XMLName xml.Name       `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 sitemapindex"`
	Maps    []sitemapEntry `xml:"sitemap"`
}

type sitemapSet struct {
	XMLName xml.Name       `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
	URLs    []sitemapEntry `xml:"url"`
}

func (a *app) sitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	if !a.discoveryEnabled() {
		http.NotFound(w, r)
		return
	}
	const publicPosts = " FROM posts WHERE publish_at <= ? AND trashed_at IS NULL"
	now, base := a.now().Unix(), a.config.siteURL
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxSitemapPages {
			http.NotFound(w, r)
			return
		}
		page = n
	} else {
		var count int
		if err := a.db.QueryRowContext(r.Context(), "SELECT COUNT(*)"+publicPosts, now).Scan(&count); err != nil {
			a.internalError(w, err)
			return
		}
		if count > sitemapPageSize {
			var index sitemapIndex
			pages := min((count+sitemapPageSize-1)/sitemapPageSize, maxSitemapPages)
			for i := 1; i <= pages; i++ {
				index.Maps = append(index.Maps, sitemapEntry{Location: base + "/sitemap.xml?page=" + strconv.Itoa(i)})
			}
			a.serveXML(w, r, "application/xml", index)
			return
		}
	}

	// Oldest first so that publishing new articles appends to the last page.
	rows, err := a.db.QueryContext(r.Context(), "SELECT slug, MAX(updated_at, publish_at)"+publicPosts+
		" ORDER BY publish_at, id LIMIT ? OFFSET ?", now, sitemapPageSize, (page-1)*sitemapPageSize)
	if err != nil {
		a.internalError(w, err)
		return
	}
	defer rows.Close()
	var set sitemapSet
	if page == 1 {
		set.URLs = append(set.URLs, sitemapEntry{Location: base + "/"})
	}
	for rows.Next() {
		var slug string
		var modified int64
		if err := rows.Scan(&slug, &modified); err != nil {
			a.internalError(w, err)
			return
		}
		set.URLs = append(set.URLs, sitemapEntry{
			Location: base + "/posts/" + url.PathEscape(slug),
			Modified: time.Unix(modified, 0).UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		a.internalError(w, err)
		return
	}
	if len(set.URLs) == 0 {
		http.NotFound(w, r)
		return
	}
	a.serveXML(w, r, "application/xml", set)
}
