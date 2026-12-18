package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/felixge/httpsnoop"
	"github.com/gorilla/mux"
	s3 "github.com/panyam/s3gen"
)

var (
	buildOnly = flag.Bool("build", false, "Generate the static site and exit")
	addr      = flag.String("addr", DefaultGatewayAddress(), "Address where the http grpc gateway endpoint is running")
)

// CSS minifier for Transform phase
var cssMinifier = &s3.CSSMinifier{
	OutputSuffix:    ".min",
	ExcludePatterns: []string{"*.min.css"},
}

var site = s3.Site{
	OutputDir:          "./output",
	ContentRoot:        "./content",
	CreateResourceBase: createResourceBase,
	TemplateFolders: []string{
		"./templates",
	},
	StaticFolders: []string{
		"/static/", "static",
		"/demos/weemap-scanner/", "demos/weemap-scanner",
	},
	DefaultBaseTemplate: s3.BaseTemplate{
		Name:   "BasePage.html",
		Params: map[any]any{"BodyTemplateName": "BaseBody"},
	},
	// Co-located asset patterns - images next to markdown files
	AssetPatterns: []string{
		"*.png", "*.jpg", "*.jpeg", "*.gif", "*.svg", "*.webp",
	},
	BuildRules: []s3.Rule{
		// cssMinifier,
	},
}

// Keep the generator's resource type, but use URL separators for its links.
func createResourceBase(res *s3.Resource) {
	base := &s3.DefaultResourceBase{Res: res}
	res.Base = base
	if err := base.LoadFrom(res); err != nil {
		log.Println("error loading page: ", err)
		return
	}
	base.Link = filepath.ToSlash(base.Link)
}

func main() {
	flag.Parse()

	if *buildOnly {
		if err := configurePagesBuild(os.Getenv("PYB_PAGES_URL")); err != nil {
			log.Fatal(err)
		}
	}
	registerXMLGenerators(&site)

	if *buildOnly {
		if err := buildStatic(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Getenv("APP_ENV") != "production" {
		site.Watch()
	}

	// Attach our site to be at /`PathPrefix`
	// The site will also take care of serving static files from /`PathPrefix`/static paths
	router := mux.NewRouter()
	router.PathPrefix(site.PathPrefix).Handler(http.StripPrefix(site.PathPrefix, &site))

	srv := &http.Server{
		Handler: withLogger(router),
		Addr:    *addr,
		// Good practice: enforce timeouts for servers you create!
		// WriteTimeout: 15 * time.Second,
		// ReadTimeout:  15 * time.Second,
	}
	log.Printf("Serving Gateway endpoint on %s:", *addr)
	log.Fatal(srv.ListenAndServe())
}

func DefaultGatewayAddress() string {
	gateway_addr := os.Getenv("BLOG_WEB_PORT")
	if gateway_addr != "" {
		return gateway_addr
	}
	return ":8080"
}

func withLogger(handler http.Handler) http.Handler {
	// the create a handler
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// pass the handler to httpsnoop to get http status and latency
		m := httpsnoop.CaptureMetrics(handler, writer, request)
		// printing exracted data
		log.Printf("http[%d]-- %s -- %s\n", m.Code, m.Duration, request.URL.Path)
	})
}

// buildStatic prepares a clean deployment without drafts or source backups.
func buildStatic() error {
	output := site.OutputDir
	stage, err := os.MkdirTemp(filepath.Dir(output), ".static-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	site.OutputDir = stage
	site.IgnoreFileFunc = func(path string) bool {
		name := filepath.Base(path)
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".bak") || name == "backup" {
			return true
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".md", ".mdx", ".html", ".htm":
			return site.GetResource(path).FrontMatter().Data["draft"] == true
		case ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp":
			// Keep assets beside a draft-only directory index out of the build.
			for _, name := range []string{"index.md", "index.mdx"} {
				index := filepath.Join(filepath.Dir(path), name)
				if _, err := os.Stat(index); err == nil && site.GetResource(index).FrontMatter().Data["draft"] == true {
					return true
				}
			}
		}
		return false
	}
	// Load article metadata before listing or parameterized pages read it.
	site.PriorityFunc = func(res *s3.Resource) int {
		name := filepath.Base(res.FullPath)
		ext := strings.ToLower(filepath.Ext(name))
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.HasPrefix(stem, "[") && strings.HasSuffix(stem, "]") {
			return 4000
		}
		switch ext {
		case ".md", ".mdx":
			return 1000
		case ".html", ".htm":
			if stem == "index" || stem == "tags" {
				return 3000
			}
			return 2000
		default:
			return 0
		}
	}
	site.Rebuild(nil)
	if pagesURL != "" {
		if err := finalizePagesBuild(stage); err != nil {
			return err
		}
	}
	// These files are build inputs or unlinked reference documents, not site pages.
	for _, path := range []string{"HeaderNavLinks.json", "ProjectsData.json", "SiteMetadata.json", "static/refs"} {
		if err := os.RemoveAll(filepath.Join(stage, path)); err != nil {
			return err
		}
	}
	license, err := os.ReadFile("LICENSE")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "LICENSE.txt"), license, 0644); err != nil {
		return err
	}
	for _, path := range []string{"index.html", "blog/index.html", "tags/index.html", "static/css/tailwind.css", "feed.xml", "sitemap.xml"} {
		if info, err := os.Stat(filepath.Join(stage, path)); err != nil || info.Size() == 0 {
			return fmt.Errorf("missing or empty build output: %s", path)
		}
	}
	if err := filepath.WalkDir(stage, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && (strings.HasSuffix(entry.Name(), ".bak") || entry.Name() == "backup") {
			return fmt.Errorf("unexpected backup file in build output: %s", path)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := os.RemoveAll(output); err != nil {
		return err
	}
	return os.Rename(stage, output)
}
