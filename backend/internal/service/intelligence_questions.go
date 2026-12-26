package service

import (
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/intelligenceiq"
	"golang.org/x/text/unicode/norm"
)

type intelligenceQuestion struct {
	ID       string
	Prompt   string
	Expected string
	// Chanshui points to the original generated question (including its
	// scoring metadata) when the question came from chanshui's IQ battery.
	Chanshui *intelligenceiq.Question
}

// legacyIntelligenceQuestions is kept only to render historical runs whose
// question_prompt was not persisted before migration 259. New probes always
// use chanshui's generated IQ question bank.
var legacyIntelligenceQuestions = []intelligenceQuestion{
	{ID: "q01", Prompt: "小明有 3 个盒子，每个盒子里有 5 个红球和 2 个蓝球。他从中取出 4 个红球后，还剩多少个球？", Expected: "17"},
	{ID: "q02", Prompt: "一个数加上 18 后乘以 2 等于 56，这个数是多少？", Expected: "10"},
	{ID: "q03", Prompt: "5 台机器 5 分钟生产 5 个零件，那么 100 台同样的机器生产 100 个零件需要多少分钟？", Expected: "5"},
	{ID: "q04", Prompt: "一列火车上午 9:20 出发，行驶 2 小时 45 分钟，几点到达？请用 24 小时制 HH:MM 回答。", Expected: "12:05"},
	{ID: "q05", Prompt: "一个长方形长 12 厘米、宽 7 厘米，它的周长是多少厘米？", Expected: "38"},
	{ID: "q06", Prompt: "书架上有 48 本书，借出三分之一后又放回 5 本，现在有多少本？", Expected: "37"},
	{ID: "q07", Prompt: "甲比乙大 5 岁，两人年龄之和是 35 岁，甲多少岁？", Expected: "20"},
	{ID: "q08", Prompt: "鸡兔同笼，共有 10 个头、28 只脚，兔有多少只？", Expected: "4"},
	{ID: "q09", Prompt: "一桶水倒出 40% 后还剩 30 升，原有多少升？", Expected: "50"},
	{ID: "q10", Prompt: "时钟显示 3 点 15 分时，时针和分针形成的较小夹角是多少度？", Expected: "7.5"},
	{ID: "q11", Prompt: "如果今天是星期三，那么 100 天后是星期几？", Expected: "星期五"},
	{ID: "q12", Prompt: "一个正方体所有棱长之和是 48 厘米，它的体积是多少立方厘米？", Expected: "64"},
}

const (
	intelligenceQuestionRound   = 10 * time.Minute
	intelligenceReasoningPrompt = "请解答下面的推理题。请先独立思考，最后单独一行只写：最终答案：<你的答案>。\n\n题目：%s"
	intelligenceAnimationPrompt = "请生成可直接运行的单文件 HTML，使用内联 SVG 绘制鹈鹕骑自行车的二维循环动画。画面必须真正动起来，不能输出静止的 SVG：鹈鹕双腿要交替踩踏、自行车车轮要持续旋转、身体和翅膀要有随骑行产生的起伏，并形成自然无缝的循环。请使用浏览器原生支持的 SMIL（<animate>/<animateTransform>）或 CSS @keyframes 实现动画（也可配合 requestAnimationFrame），动画必须自动播放并持续循环，不要依赖用户点击；不要只做颜色或透明度变化。画面以鹈鹕和自行车为主体，展示清晰的身体结构、踩踏动作和车轮转动，配合协调的背景、配色与层次。请输出完整 HTML，样式和动画代码放在 <style> 或内联 SVG 中，不要依赖任何外部资源，不要代码围栏或解释文字。"
)

// intelligenceRound selects the round bucket and question shared by all
// targets probed in the same 10-minute window. Questions are generated from
// chanshui's IQ battery (github.com/kiss-kedaya/chanshui) using the round
// bucket as the deterministic seed; the 9 question types rotate across rounds.
var (
	intelligenceRoundCacheMu sync.Mutex
	intelligenceRoundCache   = map[int64]intelligenceQuestion{}
)

func intelligenceRound(now time.Time) (int64, intelligenceQuestion) {
	bucket := now.UTC().Unix() / int64(intelligenceQuestionRound/time.Second)
	if bucket < 0 {
		bucket = -bucket
	}
	intelligenceRoundCacheMu.Lock()
	if cached, ok := intelligenceRoundCache[bucket]; ok {
		intelligenceRoundCacheMu.Unlock()
		return bucket, cached
	}
	intelligenceRoundCacheMu.Unlock()

	rng := rand.New(rand.NewSource(bucket))
	battery := intelligenceiq.GenerateBattery(rng)
	if len(battery) == 0 {
		return bucket, intelligenceQuestion{}
	}
	q := battery[int(bucket%int64(len(battery)))]
	question := intelligenceQuestion{
		ID:       q.ID,
		Prompt:   q.Prompt,
		Expected: q.Answer,
		Chanshui: &q,
	}
	intelligenceRoundCacheMu.Lock()
	if len(intelligenceRoundCache) >= 64 {
		intelligenceRoundCache = map[int64]intelligenceQuestion{}
	}
	intelligenceRoundCache[bucket] = question
	intelligenceRoundCacheMu.Unlock()
	return bucket, question
}

// intelligenceRunQuestionPrompt returns the stored prompt, falling back to the
// built-in bank for runs recorded before question_prompt was persisted.
func intelligenceRunQuestionPrompt(run IntelligenceProbeRun) string {
	if prompt := strings.TrimSpace(run.QuestionPrompt); prompt != "" {
		if decoded, err := intelligenceiq.DecodePrompt(prompt); err == nil && strings.TrimSpace(decoded) != "" {
			return decoded
		}
		return prompt
	}
	id := strings.TrimSpace(run.QuestionID)
	if idx := strings.LastIndex(id, ":"); idx >= 0 {
		id = id[idx+1:]
	}
	if id == "pelican" {
		return intelligenceAnimationPrompt
	}
	for _, q := range legacyIntelligenceQuestions {
		if q.ID == id {
			return q.Prompt
		}
	}
	return ""
}

func intelligenceReasoningPromptFor(q intelligenceQuestion) string {
	if q.Chanshui != nil && strings.TrimSpace(q.Prompt) != "" {
		return q.Prompt
	}
	return fmt.Sprintf(intelligenceReasoningPrompt, q.Prompt)
}

func judgeIntelligenceProbeAnswer(question intelligenceQuestion, response string) (bool, string) {
	if question.Chanshui != nil {
		earned, half, _ := intelligenceiq.Judge(*question.Chanshui, response)
		slot, tail := intelligenceiq.ExtractAnswer(response)
		answer := slot
		if strings.TrimSpace(answer) == "" {
			answer = tail
		}
		passed := !half && question.Chanshui.MaxScore > 0 && earned >= question.Chanshui.MaxScore
		return passed, truncateRunes(strings.TrimSpace(answer), 120)
	}
	return judgeIntelligenceAnswer(question, response)
}

var (
	intelligenceAnswerSlotRe = regexp.MustCompile(`(?i)(最终答案|最后答案|本题答案|答案|final answer|the answer is)`)
	intelligenceNumberRe     = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	intelligenceWeekdayRe    = strings.NewReplacer("周", "星期", "礼拜", "星期")
)

// judgeIntelligenceAnswer extracts the final answer and compares it with the
// question's expected answer. It only inspects the final answer slot, with a
// fallback to the tail of the response when no slot marker was emitted.
func judgeIntelligenceAnswer(question intelligenceQuestion, response string) (bool, string) {
	answer := extractIntelligenceAnswerSlot(response)
	if answer == "" {
		answer = tailRunes(response, 200)
	}
	if answer == "" {
		return false, ""
	}
	return intelligenceAnswersMatch(question.Expected, answer), truncateRunes(answer, 120)
}

func extractIntelligenceAnswerSlot(response string) string {
	cleaned := strings.ReplaceAll(response, "```", "")
	lines := strings.Split(cleaned, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		locs := intelligenceAnswerSlotRe.FindAllStringIndex(line, -1)
		if len(locs) == 0 {
			continue
		}
		loc := locs[len(locs)-1]
		rest := strings.TrimSpace(line[loc[1]:])
		rest = strings.TrimLeft(rest, ":： \t*`")
		rest = strings.Trim(rest, " \t\r*`。、，；;")
		if rest != "" {
			return rest
		}
	}
	return ""
}

func intelligenceAnswersMatch(expected, actual string) bool {
	expectedRaw := strings.TrimSpace(expected)
	actualRaw := strings.TrimSpace(actual)
	if expectedRaw == "" || actualRaw == "" {
		return false
	}

	// Time answers (e.g. 12:05) compare as normalized text after stripping
	// surrounding punctuation/units.
	if strings.Contains(expectedRaw, ":") {
		return normalizeIntelligenceText(expectedRaw) == normalizeIntelligenceText(actualRaw) ||
			strings.Contains(normalizeIntelligenceText(actualRaw), normalizeIntelligenceText(expectedRaw))
	}

	if expectedNum, ok := parseIntelligenceNumber(expectedRaw); ok {
		if actualNum, ok := intelligenceAnswerNumber(actualRaw); ok {
			return math.Abs(expectedNum-actualNum) < 1e-9
		}
		return false
	}

	expectedText := normalizeIntelligenceText(expectedRaw)
	actualText := normalizeIntelligenceText(actualRaw)
	if expectedText == actualText {
		return true
	}
	// Weekday answers may include a sentence around the final day.
	return strings.Contains(actualText, expectedText) && len(actualText) <= len(expectedText)+12
}

func parseIntelligenceNumber(raw string) (float64, bool) {
	cleaned := normalizeIntelligenceText(raw)
	cleaned = strings.TrimRight(cleaned, ".。度岁个只本分钟厘米升")
	matches := intelligenceNumberRe.FindAllString(cleaned, -1)
	if len(matches) != 1 {
		return 0, false
	}
	v, err := strconv.ParseFloat(matches[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func intelligenceAnswerNumber(raw string) (float64, bool) {
	cleaned := norm.NFKC.String(strings.TrimSpace(raw))
	cleaned = intelligenceWeekdayRe.Replace(cleaned)
	cleaned = strings.ToLower(cleaned)
	// Resolve expressions around '=': "2×(12+7)=38" takes the right side,
	// while "17 = 3×5+2" keeps the single number on the left.
	if idx := strings.LastIndex(cleaned, "="); idx >= 0 {
		left := intelligenceNumberRe.FindAllString(cleaned[:idx], -1)
		right := intelligenceNumberRe.FindAllString(cleaned[idx+1:], -1)
		if len(left) == 1 && len(right) > 1 {
			cleaned = cleaned[:idx]
		} else {
			cleaned = cleaned[idx+1:]
		}
	}
	matches := intelligenceNumberRe.FindAllString(cleaned, -1)
	if len(matches) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(matches[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func normalizeIntelligenceText(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	s = intelligenceWeekdayRe.Replace(s)
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune("。、，,；;：:!！?？*`\"'“”‘’（）()[]【】", r) {
			continue
		}
		_, _ = b.WriteRune(r)
	}
	return b.String()
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

func tailRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[len(runes)-limit:])
}
