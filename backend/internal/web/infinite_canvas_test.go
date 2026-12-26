package web

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func newInfiniteCanvasTestRouter(opts ...InfiniteCanvasOption) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SecurityHeaders(config.CSPConfig{
		Enabled: true,
		Policy:  config.DefaultCSPPolicy,
	}, nil))
	r.Use(InfiniteCanvasHandler(opts...))
	r.GET("/infinite-canvas", func(c *gin.Context) {
		c.String(http.StatusOK, "spa-shell")
	})
	return r
}

func TestInfiniteCanvasHandlerServesEmbeddedAppSameOrigin(t *testing.T) {
	t.Setenv("INFINITE_CANVAS_STATIC_DIR", "")
	t.Setenv("INFINITE_CANVAS_UPSTREAM", "")
	r := newInfiniteCanvasTestRouter()

	t.Run("redirects /canvas to /canvas/", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas", nil))
		if rec.Code != http.StatusTemporaryRedirect {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusTemporaryRedirect)
		}
		if loc := rec.Header().Get("Location"); loc != "/canvas/" {
			t.Fatalf("Location = %q, want /canvas/", loc)
		}
	})

	t.Run("serves index with same-origin frame headers", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
			t.Fatalf("canvas index body missing root: %s", rec.Body.String())
		}
		if xfo := rec.Header().Get("X-Frame-Options"); xfo != "SAMEORIGIN" {
			t.Fatalf("X-Frame-Options = %q, want SAMEORIGIN", xfo)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors 'self'") || strings.Contains(csp, "frame-ancestors 'none'") {
			t.Fatalf("unexpected CSP frame-ancestors: %s", csp)
		}
		if !strings.Contains(csp, "'unsafe-eval'") {
			t.Fatalf("canvas CSP must allow 'unsafe-eval' for provider scripts: %s", csp)
		}
		if !cspDirectiveHasValue(csp, "connect-src", "data:") || !cspDirectiveHasValue(csp, "connect-src", "blob:") {
			t.Fatalf("canvas CSP connect-src must allow data:/blob: for generated image blobs: %s", csp)
		}
		if !cspDirectiveHasValue(csp, "img-src", "data:") || !cspDirectiveHasValue(csp, "img-src", "blob:") {
			t.Fatalf("canvas CSP img-src must allow data:/blob: for generated image blobs: %s", csp)
		}
	})

	t.Run("embedded build decodes data URLs without fetch", func(t *testing.T) {
		entries, err := fs.ReadDir(infiniteCanvasEmbedded, "canvas_dist/assets")
		if err != nil {
			t.Fatalf("read embedded canvas assets: %v", err)
		}
		foundRuntime := false
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".js") {
				continue
			}
			data, err := fs.ReadFile(infiniteCanvasEmbedded, "canvas_dist/assets/"+entry.Name())
			if err != nil {
				t.Fatalf("read embedded canvas asset %s: %v", entry.Name(), err)
			}
			body := string(data)
			if !strings.Contains(body, "ImageResponseError") {
				continue
			}
			foundRuntime = true
			if !strings.Contains(body, "Invalid data URL") || !strings.Contains(body, "data:/i.test") {
				t.Fatalf("embedded canvas runtime %s is missing direct data URL decoding; rebuild canvas_dist", entry.Name())
			}
		}
		if !foundRuntime {
			t.Fatal("embedded canvas runtime bundle not found")
		}
	})

	t.Run("serves built static files", func(t *testing.T) {
		for _, tc := range []struct {
			path        string
			contentType string
			body        string
		}{
			{"/canvas/config.js", "text/javascript", "__RUNTIME_CONFIG__"},
			{"/canvas/theme-init.js", "text/javascript", "theme_store"},
			{"/canvas/logo.svg", "image/svg+xml", "<svg"},
		} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", tc.path, rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.contentType) {
				t.Fatalf("%s Content-Type = %q, want %q", tc.path, ct, tc.contentType)
			}
			if !strings.Contains(rec.Body.String(), tc.body) {
				t.Fatalf("%s body missing %q", tc.path, tc.body)
			}
		}
	})

	t.Run("falls back to canvas index for client routes", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/canvas/123", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `/canvas/assets/`) {
			t.Fatalf("expected canvas index HTML, got: %s", rec.Body.String())
		}
	})

	t.Run("missing asset returns 404 instead of index", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/assets/missing-deadbeef.js", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("does not intercept SPA shell route", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/infinite-canvas", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "spa-shell" {
			t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
		}
	})
}

func cspDirectiveHasValue(policy, directive, value string) bool {
	for _, rawDirective := range strings.Split(policy, ";") {
		fields := strings.Fields(strings.TrimSpace(rawDirective))
		if len(fields) == 0 || !strings.EqualFold(fields[0], directive) {
			continue
		}
		for _, field := range fields[1:] {
			if field == value {
				return true
			}
		}
		return false
	}
	return false
}

func TestInfiniteCanvasHandlerDisabledReturnsNotInstalled(t *testing.T) {
	r := newInfiniteCanvasTestRouter(WithInfiniteCanvasEnabled(false))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if marker := rec.Header().Get(infiniteCanvasStatusHeader); marker != "not-installed" {
		t.Fatalf("%s = %q, want not-installed", infiniteCanvasStatusHeader, marker)
	}
}

func TestInfiniteCanvasHandlerStaticDirOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("custom-canvas-index"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INFINITE_CANVAS_STATIC_DIR", dir)
	t.Setenv("INFINITE_CANVAS_UPSTREAM", "")
	r := newInfiniteCanvasTestRouter()

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); body != "custom-canvas-index" {
		t.Fatalf("body = %q, want static override", body)
	}
}

func TestParseInfiniteCanvasUpstream(t *testing.T) {
	if _, err := parseInfiniteCanvasUpstream("http://canvas:3000"); err != nil {
		t.Fatalf("valid upstream rejected: %v", err)
	}
	for _, raw := range []string{
		"",
		"ftp://canvas:3000",
		"http://user:pass@canvas:3000",
		"http://canvas:3000?x=1",
		"http://canvas:3000#frag",
	} {
		if _, err := parseInfiniteCanvasUpstream(raw); err == nil {
			t.Fatalf("upstream %q should be rejected", raw)
		}
	}
}

type canvasAIToolsStub struct {
	enabled bool
	err     error
}

func (s *canvasAIToolsStub) IsAIToolsEnabled(context.Context) (bool, error) {
	return s.enabled, s.err
}

func TestInfiniteCanvasHandlerAIToolsToggle(t *testing.T) {
	t.Setenv("INFINITE_CANVAS_STATIC_DIR", "")
	t.Setenv("INFINITE_CANVAS_UPSTREAM", "")

	t.Run("disabled AI tools returns not installed", func(t *testing.T) {
		r := newInfiniteCanvasTestRouter(WithAIToolsEnabledProvider(&canvasAIToolsStub{enabled: false}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if marker := rec.Header().Get(infiniteCanvasStatusHeader); marker != "not-installed" {
			t.Fatalf("%s = %q, want not-installed", infiniteCanvasStatusHeader, marker)
		}
	})

	t.Run("enabled AI tools serves canvas", func(t *testing.T) {
		r := newInfiniteCanvasTestRouter(WithAIToolsEnabledProvider(&canvasAIToolsStub{enabled: true}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}
