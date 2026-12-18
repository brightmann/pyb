package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	s3 "github.com/panyam/s3gen"
	"golang.org/x/net/html"
)

func TestGitHubPagesBuild(t *testing.T) {
	originalSite, originalPagesURL := site, pagesURL
	t.Cleanup(func() { site, pagesURL = originalSite, originalPagesURL })
	const base = "https://example.github.io/pyb"
	if err := configurePagesBuild(base); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "output")
	site.OutputDir = output
	registerXMLGenerators(&site)
	if err := buildStatic(); err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(output, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, check := range []struct{ file, contains string }{
		{"index.html", `href="/pyb/static/css/tailwind.css"`},
		{"index.html", `href="/pyb/feed.xml"`},
		{"blog/index.html", `/pyb/blog/page/2`},
		{"blog/page/1/index.html", `0; url=/pyb/blog/`},
		{"blog/page/2/index.html", `/pyb/blog/`},
		{"tags/index.html", `/pyb/tags/`},
		{"static/favicons/site.webmanifest", `"src": "android-chrome-96x96.png"`},
	} {
		if !strings.Contains(read(check.file), check.contains) {
			t.Errorf("%s missing %s", check.file, check.contains)
		}
	}
	var feed rssFeed
	if err := xml.Unmarshal([]byte(read("feed.xml")), &feed); err != nil {
		t.Fatal(err)
	}
	if feed.Channel.Link != base+"/" || len(feed.Channel.Items) == 0 || !strings.HasPrefix(feed.Channel.Items[0].Link, base+"/blog/") {
		t.Errorf("Pages feed has unexpected links")
	}

	var listed []string
	want := pagesPosts(true, true, 0, -1)
	if len(want) <= pagesArchiveSize {
		t.Fatal("need enough published posts to check page 2")
	}
	pageCount := (len(want) + pagesArchiveSize - 1) / pagesArchiveSize
	for p := 1; p <= pageCount; p++ {
		file := "blog/index.html"
		if p > 1 {
			file = "blog/page/" + strconv.Itoa(p) + "/index.html"
		}
		doc, err := html.Parse(strings.NewReader(read(file)))
		if err != nil {
			t.Fatal(err)
		}
		from := len(listed)
		for n := range doc.Descendants() {
			if n.Type != html.ElementNode || n.Data != "a" || n.Parent.Data != "h3" {
				continue
			}
			for _, attr := range n.Attr {
				if attr.Key == "href" {
					listed = append(listed, attr.Val)
				}
			}
		}
		if got, expected := len(listed)-from, min(pagesArchiveSize, len(want)-(p-1)*pagesArchiveSize); got != expected {
			t.Errorf("%s has %d posts, want %d", file, got, expected)
		}
	}
	if len(listed) != len(want) {
		t.Fatalf("listed %d posts, want %d", len(listed), len(want))
	}
	for i, r := range want {
		if got, expected := listed[i], r.Base.(*s3.DefaultResourceBase).Link; got != expected {
			t.Errorf("post %d: %s, want %s", i, got, expected)
		}
	}
}
