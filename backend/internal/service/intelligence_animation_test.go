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

func TestIntelligenceAnimationSandboxDocumentIgnoresModelHeadInjection(t *testing.T) {
	doc := intelligenceAnimationSandboxDocument(`<svg><script>const x = "<head><meta charset=x>";</script></svg>`)
	require.True(t, strings.HasPrefix(doc, "<!DOCTYPE html>"))
	require.Equal(t, 1, strings.Count(doc, "Content-Security-Policy"))
	require.Less(t, strings.Index(doc, "Content-Security-Policy"), strings.Index(doc, "<script>"))
}

func TestSanitizeIntelligenceAnimationHTMLStaticSVGHasNoAnimation(t *testing.T) {
	html, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(`<svg xmlns="http://www.w3.org/2000/svg"><circle cx="10" cy="10" r="5"/></svg>`)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.False(t, hasAnimation)
	require.Contains(t, html, "<svg")
}

func TestSanitizeIntelligenceAnimationHTMLKeepsLeadingStyle(t *testing.T) {
	raw := `<style>@keyframes spin{to{transform:rotate(360deg)}} .wheel{animation:spin 2s linear infinite}</style><svg xmlns="http://www.w3.org/2000/svg"><circle class="wheel"/></svg>`
	html, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(raw)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.True(t, hasAnimation)
	require.Contains(t, html, "@keyframes spin")
	require.Contains(t, html, "<svg")
}

func TestIntelligenceAnimationPromptRequiresRealMotion(t *testing.T) {
	require.Contains(t, intelligenceAnimationPrompt, "鹈鹕")
	require.Contains(t, intelligenceAnimationPrompt, "骑自行车")
	require.Contains(t, intelligenceAnimationPrompt, "SVG")
	require.Contains(t, intelligenceAnimationPrompt, "会动")
	require.Equal(t, "生成一个骑自行车的鹈鹕的 SVG，会动的的，你不需要任何测试，画出来就行", intelligenceAnimationPrompt)
}

func TestSanitizeIntelligenceAnimationHTMLRejectsFalsePositives(t *testing.T) {
	cases := []string{
		`<style>@keyframes spin{}</style><svg><circle style="animation: none"/></svg>`,
		`<style>@keyframes spin{}</style><svg><circle/></svg>`,
		`<!-- <animate attributeName="x"/> --><svg><circle/></svg>`,
		`<svg><!-- requestAnimationFrame(()=>{}) --><circle/></svg>`,
	}
	for _, raw := range cases {
		_, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(raw)
		require.True(t, ok, raw)
		require.True(t, hasSVG, raw)
		require.False(t, hasAnimation, raw)
	}

	rawWAAPI := `<svg><script>document.querySelector('circle').animate([{transform:'rotate(0deg)'},{transform:'rotate(360deg)'}],{duration:1000,iterations:Infinity})</script></svg>`
	_, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(rawWAAPI)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.True(t, hasAnimation)
}

func TestFindIntelligenceHTMLStartIgnoresHeader(t *testing.T) {
	raw := `<header>header</header><svg><circle/></svg>`
	require.Equal(t, strings.Index(raw, "<svg>"), findIntelligenceHTMLStart(raw))
}
