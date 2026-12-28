package service

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const intelligenceAnimationMaxHTMLBytes = 512 << 10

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
	clean := intelligenceStripMarkupComments(lower)
	hasSMIL := strings.Contains(clean, "<animate") ||
		strings.Contains(clean, "<set ") ||
		strings.Contains(clean, "<set>")
	hasCSS := intelligenceHasActiveCSSAnimation(clean)
	// JavaScript 动画检测只作用于 <script> 块内容与 on* 事件属性值，
	// 避免可见文本中的撇号/URL 被当作 JS 字符串或注释而吞掉后续标记。
	hasJS := intelligenceJSAnimationCallRe.MatchString(intelligenceExtractJSContexts(doc))
	hasAnimation = hasSMIL || hasCSS || hasJS
	return doc, true, hasAnimation, true
}

var (
	intelligenceHTMLCommentRe     = regexp.MustCompile(`(?s)<!--.*?-->`)
	intelligenceCSSCommentRe      = regexp.MustCompile(`(?s)/\*.*?\*/`)
	intelligenceCSSAnimationRe    = regexp.MustCompile(`(?i)animation(?:-name)?\s*:\s*([^;{}"']+)`)
	intelligenceJSAnimationCall   = regexp.MustCompile(`(?i)(?:requestanimationframe|setinterval|settimeout)\s*\(|\.animate\s*\(`)
	intelligenceJSAnimationCallRe = intelligenceJSAnimationCall
)

func intelligenceStripMarkupComments(s string) string {
	s = intelligenceHTMLCommentRe.ReplaceAllString(s, " ")
	return intelligenceCSSCommentRe.ReplaceAllString(s, " ")
}

// intelligenceExtractJSContexts returns the JS-bearing parts of the document
// for animation-call detection: the bodies of <script> blocks and the values
// of on* event attributes (e.g. onload="..."). Strings and comments inside
// those contexts are stripped so mere mentions of setTimeout( do not count.
// Visible text elsewhere (apostrophes, URLs) is never interpreted as JS.
var (
	intelligenceScriptBlockRe = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script\s*>`)
	intelligenceEventAttrRe   = regexp.MustCompile(`(?i)\bon[a-z]+\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
)

func intelligenceExtractJSContexts(doc string) string {
	var b strings.Builder
	for _, match := range intelligenceScriptBlockRe.FindAllStringSubmatch(doc, -1) {
		if len(match) > 1 {
			_, _ = b.WriteString(intelligenceStripJSStringsAndComments(match[1]))
			_ = b.WriteByte('\n')
		}
	}
	for _, match := range intelligenceEventAttrRe.FindAllStringSubmatch(doc, -1) {
		for _, group := range match[1:] {
			if group != "" {
				_, _ = b.WriteString(intelligenceStripJSStringsAndComments(group))
				_ = b.WriteByte('\n')
				break
			}
		}
	}
	return b.String()
}

// intelligenceStripJSStringsAndComments removes JS string literals, template
// literals and line/block comments before scanning for real animation calls.
// This prevents a static SVG whose text happens to contain "setTimeout(" from
// being accepted as animated.
func intelligenceStripJSStringsAndComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			quote := c
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == quote {
					break
				}
				i++
			}
			_ = b.WriteByte(' ')
		case c == '/' && i+1 < n && s[i+1] == '/':
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			_ = b.WriteByte(' ')
		case c == '/' && i+1 < n && s[i+1] == '*':
			i += 2
			for i+1 < n && (s[i] != '*' || s[i+1] != '/') {
				i++
			}
			i++
			_ = b.WriteByte(' ')
		default:
			_ = b.WriteByte(c)
		}
	}
	return b.String()
}

func intelligenceHasActiveCSSAnimation(lower string) bool {
	if !strings.Contains(lower, "@keyframes") {
		return false
	}
	matches := intelligenceCSSAnimationRe.FindAllStringSubmatch(lower, -1)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		value := strings.ReplaceAll(match[1], ",", " ")
		active := false
		for _, token := range strings.Fields(value) {
			if token == "none" || strings.HasPrefix(token, "!") {
				continue
			}
			active = true
			break
		}
		if active {
			return true
		}
	}
	return false
}

func findIntelligenceHTMLStart(s string) int {
	lower := strings.ToLower(s)
	best := -1
	for _, marker := range []string{"<!doctype html", "<html", "<head>", "<head ", "<body", "<style", "<script", "<svg"} {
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
const intelligenceAnimationCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none';"

// intelligenceAnimationSandboxDocument wraps the model document in a fixed
// shell. The strict CSP meta tag is always emitted before any model markup so
// model-controlled content (for example <header>, comments or script strings)
// can never change where the policy is inserted.
func intelligenceAnimationSandboxDocument(html string) string {
	trimmed := strings.TrimSpace(html)
	return "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><meta http-equiv=\"Content-Security-Policy\" content=\"" + intelligenceAnimationCSP + "\"><style>html,body{margin:0;padding:0;width:100%;height:100%;overflow:hidden;background:#fff}svg{display:block;width:100%;height:100%}</style></head><body>" + trimmed + "</body></html>"
}
