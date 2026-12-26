package service

import (
	"strings"
	"unicode/utf8"
)

const intelligenceAnimationMaxHTMLBytes = 160 << 10

// sanitizeIntelligenceAnimationHTML extracts the model's HTML/SVG document
// from a response and performs structural checks. Rendering happens only in
// the browser inside an opaque-origin sandboxed iframe; this function never
// executes or trusts the received markup.
func sanitizeIntelligenceAnimationHTML(raw string) (html string, hasSVG, hasAnimation bool, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, false, false
	}

	start := findIntelligenceHTMLStart(trimmed)
	if start < 0 {
		return "", false, false, false
	}
	doc := strings.TrimSpace(trimmed[start:])
	if idx := strings.LastIndex(doc, "```"); idx >= 0 && strings.TrimSpace(doc[idx+3:]) == "" {
		doc = strings.TrimSpace(doc[:idx])
	}
	if len(doc) > intelligenceAnimationMaxHTMLBytes {
		return "", false, false, false
	}
	if !utf8.ValidString(doc) {
		doc = strings.ToValidUTF8(doc, "")
	}
	lower := strings.ToLower(doc)
	if !strings.Contains(lower, "<svg") {
		return "", false, false, false
	}
	hasAnimation = strings.Contains(lower, "<animate") ||
		strings.Contains(lower, "@keyframes") ||
		strings.Contains(lower, "requestanimationframe") ||
		strings.Contains(lower, "setinterval") ||
		strings.Contains(lower, "settimeout") ||
		strings.Contains(lower, "animation:") ||
		strings.Contains(lower, "animation-duration") ||
		strings.Contains(lower, "<script")
	return doc, true, hasAnimation, true
}

func findIntelligenceHTMLStart(s string) int {
	lower := strings.ToLower(s)
	best := -1
	for _, marker := range []string{"<!doctype html", "<html", "<svg"} {
		idx := strings.Index(lower, marker)
		if idx >= 0 && (best < 0 || idx < best) {
			best = idx
		}
	}
	return best
}

// intelligenceAnimationSandboxDocument wraps the model document with a strict
// CSP meta tag. The iframe additionally uses sandbox="allow-scripts" without
// allow-same-origin, so model scripts cannot access the admin origin.
func intelligenceAnimationSandboxDocument(html string) string {
	lower := strings.ToLower(strings.TrimSpace(html))
	// Always prepend our strict CSP: multiple policies intersect, so a CSP
	// supplied later by the model can never loosen this one.
	const meta = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none';">`
	if idx := strings.Index(lower, "<head"); idx >= 0 {
		if end := strings.Index(lower[idx:], ">"); end >= 0 {
			insertAt := idx + end + 1
			return html[:insertAt] + meta + html[insertAt:]
		}
	}
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
		if end := strings.Index(lower, ">"); end >= 0 {
			return html[:end+1] + "<head>" + meta + "</head>" + html[end+1:]
		}
	}
	return "<!DOCTYPE html><html><head>" + meta + "</head><body>" + html + "</body></html>"
}
