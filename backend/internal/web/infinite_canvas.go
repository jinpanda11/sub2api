package web

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

const (
	infiniteCanvasPath            = "/canvas"
	infiniteCanvasPrefix          = "/canvas/"
	infiniteCanvasStatusHeader    = "X-Infinite-Canvas-Status"
	infiniteCanvasNotInstalledMsg = "Infinite Canvas is not installed on this host"
)

//go:embed all:canvas_dist
var infiniteCanvasEmbedded embed.FS

// AIToolsEnabledProvider reports the admin-side ai_tools_enabled setting.
type AIToolsEnabledProvider interface {
	IsAIToolsEnabled(ctx context.Context) (bool, error)
}

type infiniteCanvasOptions struct {
	enabled bool
	aiTools AIToolsEnabledProvider
}

// InfiniteCanvasOption configures the Infinite Canvas HTTP handler.
type InfiniteCanvasOption func(*infiniteCanvasOptions)

// WithInfiniteCanvasEnabled controls whether /canvas is served (false -> 404).
func WithInfiniteCanvasEnabled(enabled bool) InfiniteCanvasOption {
	return func(o *infiniteCanvasOptions) {
		o.enabled = enabled
	}
}

// WithAIToolsEnabledProvider gates /canvas on the admin AI Tools feature switch.
func WithAIToolsEnabledProvider(provider AIToolsEnabledProvider) InfiniteCanvasOption {
	return func(o *infiniteCanvasOptions) {
		o.aiTools = provider
	}
}

// InfiniteCanvasHandler serves the bundled Infinite Canvas web app on the same
// origin under /canvas/. The embedded build is the default (out-of-the-box), and
// operators can override it with INFINITE_CANVAS_STATIC_DIR or
// INFINITE_CANVAS_UPSTREAM for external deployments.
func InfiniteCanvasHandler(opts ...InfiniteCanvasOption) gin.HandlerFunc {
	options := infiniteCanvasOptions{enabled: true}
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	embeddedFS, err := fs.Sub(infiniteCanvasEmbedded, "canvas_dist")
	if err != nil {
		embeddedFS = nil
	}

	var proxy *httputil.ReverseProxy
	if rawUpstream := strings.TrimSpace(os.Getenv("INFINITE_CANVAS_UPSTREAM")); rawUpstream != "" {
		parsed, err := parseInfiniteCanvasUpstream(rawUpstream)
		if err != nil {
			log.Printf("infinite canvas upstream disabled: %v", err)
		} else {
			proxy = newInfiniteCanvasProxy(parsed)
		}
	}

	var staticFS fs.FS
	if proxy == nil {
		if staticDir := strings.TrimSpace(os.Getenv("INFINITE_CANVAS_STATIC_DIR")); staticDir != "" {
			if dirFS, ok := openInfiniteCanvasStaticDir(staticDir); ok {
				staticFS = dirFS
			} else {
				log.Printf("infinite canvas static dir unavailable: %s; falling back to embedded build", staticDir)
			}
		}
		if staticFS == nil && embeddedFS != nil {
			if info, err := fs.Stat(embeddedFS, "index.html"); err == nil && !info.IsDir() {
				staticFS = embeddedFS
			}
		}
	}

	return func(c *gin.Context) {
		if !isInfiniteCanvasPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		if !options.enabled {
			serveInfiniteCanvasNotInstalled(c)
			c.Abort()
			return
		}
		if options.aiTools != nil {
			enabled, err := options.aiTools.IsAIToolsEnabled(c.Request.Context())
			if err != nil || !enabled {
				c.Header("Cache-Control", "no-store")
				serveInfiniteCanvasNotInstalled(c)
				c.Abort()
				return
			}
		}

		// This route is framed by the Sub2API SPA (/infinite-canvas) on the same origin.
		middleware.AllowSameOriginCanvasEmbedHeaders(c.Writer.Header())

		if c.Request.URL.Path == infiniteCanvasPath {
			target := infiniteCanvasPrefix
			if c.Request.URL.RawQuery != "" {
				target += "?" + c.Request.URL.RawQuery
			}
			c.Redirect(http.StatusTemporaryRedirect, target)
			c.Abort()
			return
		}

		if proxy != nil {
			proxy.ServeHTTP(c.Writer, c.Request)
			c.Abort()
			return
		}
		if staticFS == nil {
			serveInfiniteCanvasNotInstalled(c)
			c.Abort()
			return
		}
		if !serveInfiniteCanvasFile(c, staticFS) {
			serveInfiniteCanvasNotInstalled(c)
			c.Abort()
		}
	}
}

func isInfiniteCanvasPath(pathName string) bool {
	return pathName == infiniteCanvasPath || strings.HasPrefix(pathName, infiniteCanvasPrefix)
}

func serveInfiniteCanvasNotInstalled(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header(infiniteCanvasStatusHeader, "not-installed")
	if c.Request.Method == http.MethodHead {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.String(http.StatusNotFound, infiniteCanvasNotInstalledMsg)
}

func openInfiniteCanvasStaticDir(dir string) (fs.FS, bool) {
	info, err := os.Stat(dir) //nolint:gosec // G703: dir is server-configured static/embedded asset path, not request input
	if err != nil || !info.IsDir() {
		return nil, false
	}
	index := filepath.Join(dir, "index.html")
	if st, err := os.Stat(index); err != nil || st.IsDir() { //nolint:gosec // G703: index path derives from the same server-configured static dir
		return nil, false
	}
	return os.DirFS(dir), true
}

func parseInfiniteCanvasUpstream(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty upstream")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid upstream host")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("upstream must not contain query or fragment")
	}
	return &url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path}, nil
}

func newInfiniteCanvasProxy(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(target)
			req.Out.Host = target.Host
		},
		ModifyResponse: func(res *http.Response) error {
			if res != nil {
				middleware.AllowSameOriginCanvasEmbedHeaders(res.Header)
			}
			return nil
		},
	}
}

func serveInfiniteCanvasFile(c *gin.Context, fsys fs.FS) bool {
	rel := strings.TrimPrefix(c.Request.URL.Path, infiniteCanvasPath)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = "index.html"
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "" {
		clean = "index.html"
	}

	if f, info, ok := openInfiniteCanvasAsset(fsys, clean); ok {
		serveInfiniteCanvasAsset(c, clean, f, info)
		return true
	}

	// Asset-like paths must 404 instead of returning HTML.
	if isInfiniteCanvasAssetPath(clean) {
		c.Header("Cache-Control", "no-store")
		http.NotFound(c.Writer, c.Request)
		return true
	}

	// SPA routes under /canvas/ fall back to the canvas index.html.
	if f, info, ok := openInfiniteCanvasAsset(fsys, "index.html"); ok {
		serveInfiniteCanvasAsset(c, "index.html", f, info)
		return true
	}
	return false
}

func isInfiniteCanvasAssetPath(clean string) bool {
	if path.Ext(clean) != "" {
		return true
	}
	for _, prefix := range []string{"assets/", "agents/", "icons/", "sponsors/"} {
		if strings.HasPrefix(clean, prefix) {
			return true
		}
	}
	return false
}

func openInfiniteCanvasAsset(fsys fs.FS, name string) (fs.File, fs.FileInfo, bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, nil, false
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		return nil, nil, false
	}
	return f, info, true
}

func serveInfiniteCanvasAsset(c *gin.Context, name string, f fs.File, info fs.FileInfo) {
	defer func() { _ = f.Close() }()

	if strings.HasPrefix(name, "assets/") {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.Header("Cache-Control", "no-cache")
	}
	contentType := infiniteCanvasContentType(name)
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}

	modTime := info.ModTime()
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, info.Name(), modTime, rs)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	http.ServeContent(c.Writer, c.Request, info.Name(), modTime, strings.NewReader(string(data)))
}

func infiniteCanvasContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".wasm":
		return "application/wasm"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".map":
		return "application/json"
	}
	if ext := path.Ext(name); ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			return detected
		}
	}
	return "application/octet-stream"
}
