package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSanitizeIntelligenceAnimationHTML(t *testing.T) {
	raw := "这是动画：\n```html\n<!DOCTYPE html><html><head><style>@keyframes ride{}</style></head><body><svg><animate attributeName=\"x\"/></svg></body></html>\n```"
	html, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(raw)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.True(t, hasAnimation)
	require.True(t, strings.HasPrefix(html, "<!DOCTYPE html>"))
	require.NotContains(t, html, "```")

	_, _, _, ok = sanitizeIntelligenceAnimationHTML("没有代码")
	require.False(t, ok)

	_, _, _, ok = sanitizeIntelligenceAnimationHTML("<html><body>plain</body></html>")
	require.False(t, ok)

	rawSVG := `<svg xmlns="http://www.w3.org/2000/svg"><script>requestAnimationFrame(()=>{})</script></svg>`
	html, hasSVG, hasAnimation, ok = sanitizeIntelligenceAnimationHTML(rawSVG)
	require.True(t, ok)
	require.Equal(t, rawSVG, html)
	require.True(t, hasSVG)
	require.True(t, hasAnimation)
}

func TestSanitizeIntelligenceAnimationHTMLRejectsOversized(t *testing.T) {
	raw := "<html><head></head><body><svg>" + strings.Repeat("a", intelligenceAnimationMaxHTMLBytes) + "</svg></body></html>"
	_, _, _, ok := sanitizeIntelligenceAnimationHTML(raw)
	require.False(t, ok)
}

func TestIntelligenceAnimationSandboxDocumentInjectsStrictCSP(t *testing.T) {
	doc := intelligenceAnimationSandboxDocument("<!DOCTYPE html><html><head><title>t</title></head><body><svg></svg></body></html>")
	require.Contains(t, doc, "Content-Security-Policy")
	require.Contains(t, doc, "default-src 'none'")
	require.Contains(t, doc, "connect-src 'none'")
	require.Less(t, strings.Index(doc, "Content-Security-Policy"), strings.Index(doc, "<title>"))

	wrapped := intelligenceAnimationSandboxDocument("<svg><circle/></svg>")
	require.Contains(t, wrapped, "<!DOCTYPE html>")
	require.Contains(t, wrapped, wrappedCSP)
}

const wrappedCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none';"
