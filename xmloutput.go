package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	s3 "github.com/panyam/s3gen"
)

const (
	feedBaseURL    = "https://panyam.github.io"
	sitemapBaseURL = "https://buildmage.com"
	feedMaxItems   = 20
)

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string     `xml:"title"`
	Link        string     `xml:"link"`
	Description string     `xml:"description"`
	PubDate     string     `xml:"pubDate,omitempty"`
	Items       []rssEntry `xml:"item"`
}

type rssEntry struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description,omitempty"`
	PubDate     string `xml:"pubDate,omitempty"`
	GUID        string `xml:"guid"`
	date        time.Time
}

type sitemap struct {
	XMLName xml.Name       `xml:"urlset"`
	XMLNS   string         `xml:"xmlns,attr"`
	URLs    []sitemapEntry `xml:"url"`
}

type sitemapEntry struct {
	Loc        string  `xml:"loc"`
	LastMod    string  `xml:"lastmod,omitempty"`
	ChangeFreq string  `xml:"changefreq"`
	Priority   float64 `xml:"priority"`
}

// s3gen v0.1.11 matches and formats XML URLs using native file paths.
// Normalize to URL separators before matching posts or building links.
func registerXMLGenerators(site *s3.Site) {
	if site.Hooks == nil {
		site.Hooks = s3.NewHookRegistry()
	}
	var items []rssEntry
	var urls []sitemapEntry
	site.Hooks.OnPhaseStart(s3.PhaseDiscover, func(*s3.BuildContext) {
		items, urls = nil, nil
	})
	site.Hooks.OnResourceProcessed(func(ctx *s3.BuildContext, res *s3.Resource, targets []*s3.Resource) {
		for _, target := range targets {
			if filepath.Ext(target.FullPath) != ".html" {
				continue
			}
			rel, err := filepath.Rel(ctx.Site.OutputDir, target.FullPath)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			rel = filepath.ToSlash(rel)
			urlPath := "/" + strings.TrimSuffix(strings.TrimSuffix(rel, "index.html"), "/")
			if urlPath != "/" {
				urlPath += "/"
			}
			entry := sitemapEntry{Loc: sitemapBaseURL + urlPath, ChangeFreq: "weekly", Priority: 0.5}
			if info, err := os.Stat(target.FullPath); err == nil {
				entry.LastMod = info.ModTime().Format("2006-01-02")
			}
			urls = append(urls, entry)

			if res == nil || !strings.HasPrefix(rel, "blog/") || rel == "blog/index.html" {
				continue
			}
			data := res.FrontMatter().Data
			title, _ := data["title"].(string)
			if title == "" {
				continue
			}
			description, _ := data["description"].(string)
			link := feedBaseURL + urlPath
			item := rssEntry{Title: title, Link: link, GUID: link, Description: description}
			switch date := data["date"].(type) {
			case string:
				item.date, _ = time.Parse("2006-01-02", date)
			case time.Time:
				item.date = date
			}
			if !item.date.IsZero() {
				item.PubDate = item.date.Format(time.RFC1123Z)
			}
			items = append(items, item)
		}
	})
	site.Hooks.OnPhaseEnd(s3.PhaseFinalize, func(ctx *s3.BuildContext) {
		if len(urls) > 0 {
			ctx.AddError(writeBuildXML(ctx.Site.OutputDir, "sitemap.xml", sitemap{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: urls}))
		}
		if len(items) == 0 {
			return
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].date.After(items[j].date) })
		channel := rssChannel{
			Title: "Sri's Blog", Link: feedBaseURL,
			Description: "Writings on software engineering, Go, and more",
			PubDate:     items[0].PubDate, Items: items[:min(len(items), feedMaxItems)],
		}
		ctx.AddError(writeBuildXML(ctx.Site.OutputDir, "feed.xml", rssFeed{Version: "2.0", Channel: channel}))
	})
}

func writeBuildXML(dir, name string, value any) error {
	data, err := xml.MarshalIndent(value, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), append([]byte(xml.Header), data...), 0644)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}
