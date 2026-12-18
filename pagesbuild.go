package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	gotl "github.com/panyam/goutils/template"
	s3 "github.com/panyam/s3gen"
	"golang.org/x/net/html"
)

const pagesArchiveSize = 5

var pagesURL string

// Keep root-hosted deployments unchanged. Only the Pages workflow opts in.
func configurePagesBuild(base string) error {
	if base == "" {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid PYB_PAGES_URL: %q", base)
	}
	pagesURL = strings.TrimRight(u.String(), "/")
	site.PathPrefix = strings.TrimRight(u.Path, "/")
	site.CommonFuncMap = map[string]any{
		"PagesByDate":      pagesPosts,
		"PagesArchiveSize": func() int { return pagesArchiveSize },
		"json": func(name, field string) (any, error) {
			value, err := site.Json(name, field)
			if err == nil && name == "SiteMetadata.json" && field == "" {
				if meta, ok := value.(map[string]any); ok {
					meta["MaxPostsPerPage"] = pagesArchiveSize
					meta["SiteUrl"] = pagesURL
				}
			}
			return value, err
		},
	}
	return nil
}

// Filter before counting and slicing, with a stable tie-break for equal dates.
func pagesPosts(hideDrafts, desc bool, offset, count any) []*s3.Resource {
	var posts []*s3.Resource
	for _, r := range site.GetPagesByDate(hideDrafts, desc, 0, -1) {
		rel := strings.TrimPrefix(filepath.ToSlash(r.RelPath()), "/")
		if !strings.HasPrefix(rel, "blog/") || strings.HasPrefix(rel, "blog/page/") || rel == "blog/index.html" || r.FrontMatter().Data["hideInIndex"] == true {
			continue
		}
		posts = append(posts, r)
	}
	sort.SliceStable(posts, func(i, j int) bool {
		a := posts[i].Base.(*s3.DefaultResourceBase)
		b := posts[j].Base.(*s3.DefaultResourceBase)
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.Link < b.Link
		}
		if desc {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})
	posts = posts[min(len(posts), max(0, gotl.ToInt(offset))):]
	if n := gotl.ToInt(count); n > 0 && n < len(posts) {
		posts = posts[:n]
	}
	return posts
}

func finalizePagesBuild(dir string) error {
	// The generator also emits /blog/page/1; keep that address as a redirect.
	first := filepath.Join(dir, "blog", "page", "1", "index.html")
	if _, err := os.Stat(first); err == nil {
		link := html.EscapeString(site.PathPrefix + "/blog/")
		if err := os.WriteFile(first, []byte(`<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0; url=`+link+`"><link rel="canonical" href="`+link+`"><a href="`+link+`">Blog</a>`), 0644); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(file) != ".html" {
			return err
		}
		return prefixPageLinks(file)
	}); err != nil {
		return err
	}
	if err := rewritePagesXML(dir); err != nil {
		return err
	}
	manifest := filepath.Join(dir, "static", "favicons", "site.webmanifest")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	data = bytes.ReplaceAll(data, []byte(`"/android-chrome-96x96.png"`), []byte(`"android-chrome-96x96.png"`))
	if err := os.WriteFile(manifest, data, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".nojekyll"), nil, 0644)
}

// The generator prefixes its own links; handle root-relative HTML in posts,
// the footer, RSS link, and bundled demo without rewriting external URLs.
func prefixPageLinks(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	prefix := site.PathPrefix
	z := html.NewTokenizer(bytes.NewReader(data))
	var out bytes.Buffer
	for {
		switch z.Next() {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return fmt.Errorf("tokenize %s: %w", file, z.Err())
			}
			if bytes.Equal(data, out.Bytes()) {
				return nil
			}
			return os.WriteFile(file, out.Bytes(), 0644)
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := bytes.Clone(z.Raw())
			token := z.Token()
			changed := false
			for i, attr := range token.Attr {
				switch attr.Key {
				case "href", "src", "poster", "action":
					if prefix != "" && strings.HasPrefix(attr.Val, "/") && !strings.HasPrefix(attr.Val, "//") && attr.Val != prefix && !strings.HasPrefix(attr.Val, prefix+"/") {
						token.Attr[i].Val = prefix + attr.Val
						changed = true
					}
				}
			}
			if changed {
				out.WriteString(token.String())
			} else {
				out.Write(raw)
			}
		default:
			out.Write(z.Raw())
		}
	}
}

func rewritePagesXML(dir string) error {
	var feed rssFeed
	var sm sitemap
	for name, dest := range map[string]any{"feed.xml": &feed, "sitemap.xml": &sm} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if err := xml.Unmarshal(data, dest); err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
	}
	feed.Channel.Link = pagesURL + "/"
	for i := range feed.Channel.Items {
		item := &feed.Channel.Items[i]
		item.Link = pagesURL + strings.TrimPrefix(item.Link, feedBaseURL)
		item.GUID = item.Link
	}
	entries := sm.URLs[:0]
	for _, entry := range sm.URLs {
		local := strings.TrimPrefix(entry.Loc, sitemapBaseURL)
		if path.Clean(local) == "/blog/page/1" {
			continue
		}
		entry.Loc = pagesURL + local
		entries = append(entries, entry)
	}
	sm.URLs = entries
	if err := writeBuildXML(dir, "feed.xml", feed); err != nil {
		return err
	}
	return writeBuildXML(dir, "sitemap.xml", sm)
}
