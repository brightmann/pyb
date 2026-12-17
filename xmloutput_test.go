package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticBuildXMLAndLinks(t *testing.T) {
	originalSite := site
	t.Cleanup(func() { site = originalSite })
	site.OutputDir = filepath.Join(t.TempDir(), "output")
	output := site.OutputDir
	registerXMLGenerators(&site)
	if err := buildStatic(); err != nil {
		t.Fatal(err)
	}

	read := func(relativePath string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(output, relativePath))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	var feed rssFeed
	if err := xml.Unmarshal(read("feed.xml"), &feed); err != nil {
		t.Fatal(err)
	}
	if feed.Version != "2.0" || len(feed.Channel.Items) == 0 || len(feed.Channel.Items) > feedMaxItems {
		t.Fatalf("unexpected RSS version %q or item count %d", feed.Version, len(feed.Channel.Items))
	}
	for _, item := range feed.Channel.Items {
		if !strings.HasPrefix(item.Link, feedBaseURL+"/blog/") || item.Link == feedBaseURL+"/blog/" || strings.Contains(item.Link, `\`) {
			t.Errorf("invalid RSS article URL %q", item.Link)
		}
	}

	var siteMap sitemap
	if err := xml.Unmarshal(read("sitemap.xml"), &siteMap); err != nil {
		t.Fatal(err)
	}
	foundBlog := false
	for _, entry := range siteMap.URLs {
		foundBlog = foundBlog || entry.Loc == sitemapBaseURL+"/blog/"
		if strings.Contains(entry.Loc, `\`) {
			t.Errorf("invalid sitemap URL %q", entry.Loc)
		}
	}
	if !foundBlog {
		t.Error("sitemap is missing the blog index URL")
	}
	if strings.Contains(strings.ToLower(string(read("index.html"))), `href="/blog%5c`) {
		t.Error("homepage article links contain encoded Windows path separators")
	}
}
