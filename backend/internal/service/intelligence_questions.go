package service

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type intelligenceQuestion struct {
	ID       string
	Prompt   string
	Expected string
}

// intelligenceQuestions is a small verifiable reasoning bank. The same
// question is selected for every target in the same 10-minute wall-clock
// round so cards can be compared with each other.
var intelligenceQuestions = []intelligenceQuestion{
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
	intelligenceAnimationPrompt = "请生成可直接运行的单文件 HTML，使用内联 SVG 绘制鹈鹕骑自行车的二维循环动画。画面以鹈鹕和自行车为主体，展示清晰的身体结构、踩踏动作和车轮转动，配合协调的背景、配色与层次。请保持内联 SVG 与动画代码精炼紧凑，不要依赖任何外部资源，只输出完整 HTML，不要代码围栏或解释文字。"
)

// intelligenceRound selects the round bucket and question shared by all
// targets probed in the same 10-minute window.
func intelligenceRound(now time.Time) (int64, intelligenceQuestion) {
	bucket := now.UTC().Unix() / int64(intelligenceQuestionRound/time.Second)
	if bucket < 0 {
		bucket = -bucket
	}
	idx := int(bucket % int64(len(intelligenceQuestions)))
	return bucket, intelligenceQuestions[idx]
}

// intelligenceRunQuestionPrompt returns the stored prompt, falling back to the
// built-in bank for runs recorded before question_prompt was persisted.
func intelligenceRunQuestionPrompt(run IntelligenceProbeRun) string {
	if prompt := strings.TrimSpace(run.QuestionPrompt); prompt != "" {
		return prompt
	}
	id := strings.TrimSpace(run.QuestionID)
	if idx := strings.LastIndex(id, ":"); idx >= 0 {
		id = id[idx+1:]
	}
	if id == "pelican" {
		return intelligenceAnimationPrompt
	}
	for _, q := range intelligenceQuestions {
		if q.ID == id {
			return q.Prompt
		}
	}
	return ""
}

func intelligenceReasoningPromptFor(q intelligenceQuestion) string {
	return fmt.Sprintf(intelligenceReasoningPrompt, q.Prompt)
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
		if actualNum, ok := lastIntelligenceNumber(actualRaw); ok {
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

func lastIntelligenceNumber(raw string) (float64, bool) {
	cleaned := normalizeIntelligenceText(raw)
	matches := intelligenceNumberRe.FindAllString(cleaned, -1)
	if len(matches) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(matches[len(matches)-1], 64)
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
