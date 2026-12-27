package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGenerateIntelligenceDetectionQuestionsUniqueReproducible(t *testing.T) {
	const count = IntelligenceDetectionQuestionCount
	setA := generateIntelligenceDetectionQuestions(4242, count)
	require.Len(t, setA, count)
	seen := map[string]bool{}
	for _, q := range setA {
		require.False(t, seen[q.Prompt], "duplicate prompt within one detection")
		seen[q.Prompt] = true
		require.NotNil(t, q.Chanshui)
		require.NotEmpty(t, q.ID)
		require.NotEmpty(t, q.Expected)
		require.Contains(t, q.Prompt, "最终答案")
	}
	// Same seed reproduces the exact same ordered set.
	setB := generateIntelligenceDetectionQuestions(4242, count)
	require.Equal(t, len(setA), len(setB))
	for i := range setA {
		require.Equal(t, setA[i].Prompt, setB[i].Prompt)
		require.Equal(t, setA[i].Expected, setB[i].Expected)
	}
	// Different seeds produce different sets.
	setC := generateIntelligenceDetectionQuestions(99, count)
	differ := false
	for i := range setA {
		if setA[i].Prompt != setC[i].Prompt {
			differ = true
			break
		}
	}
	require.True(t, differ)
}

func TestGenerateIntelligenceDetectionQuestionsBalancedEncodings(t *testing.T) {
	const count = IntelligenceDetectionQuestionCount
	set := generateIntelligenceDetectionQuestions(777, count)
	counts := map[string]int{"hex": 0, "base64": 0, "url": 0}
	for _, q := range set {
		switch {
		case strings.Contains(q.Prompt, "[HEX]"):
			counts["hex"]++
		case strings.Contains(q.Prompt, "[BASE64]"):
			counts["base64"]++
		case strings.Contains(q.Prompt, "[URL]"):
			counts["url"]++
		}
	}
	// BalancedEncodings keeps URL/Hex/Base64 roughly even inside every battery,
	// so across ~6 batteries the three modes stay close to each other.
	total := counts["hex"] + counts["base64"] + counts["url"]
	require.GreaterOrEqual(t, total, count-2)
	for mode, n := range counts {
		require.Greater(t, n, 0, "encoding %s missing from detection set", mode)
		require.Less(t, n, total/2+total/10, "encoding %s over-represented: %+v", mode, counts)
	}
}

func TestJudgeIntelligenceAnswer(t *testing.T) {
	cases := []struct {
		name     string
		question intelligenceQuestion
		response string
		wantPass bool
	}{
		{
			name:     "final answer slot with unit",
			question: intelligenceQuestion{Expected: "17"},
			response: "3 × (5+2) - 4 = 17\n最终答案：17个",
			wantPass: true,
		},
		{
			name:     "different slot marker",
			question: intelligenceQuestion{Expected: "10"},
			response: "思考过程省略\n答案: 10",
			wantPass: true,
		},
		{
			name:     "wrong answer",
			question: intelligenceQuestion{Expected: "17"},
			response: "最终答案：18",
			wantPass: false,
		},
		{
			name:     "fallback tail without marker",
			question: intelligenceQuestion{Expected: "64"},
			response: "体积是 64 立方厘米。\n64",
			wantPass: true,
		},
		{
			name:     "arithmetic expression takes the final number",
			question: intelligenceQuestion{Expected: "38"},
			response: "最终答案：2×(12+7)=38",
			wantPass: true,
		},
		{
			name:     "time with full-width colon",
			question: intelligenceQuestion{Expected: "12:05"},
			response: "最终答案：12：05",
			wantPass: true,
		},
		{
			name:     "weekday abbreviation",
			question: intelligenceQuestion{Expected: "星期五"},
			response: "100 天后是周五。最终答案：周五",
			wantPass: true,
		},
		{
			name:     "answer followed by parenthesized expression takes first number",
			question: intelligenceQuestion{Expected: "17"},
			response: "最终答案：17（3×5+2）",
			wantPass: true,
		},
		{
			name:     "answer with arithmetic expression after equals",
			question: intelligenceQuestion{Expected: "17"},
			response: "最终答案：3×5+2=17",
			wantPass: true,
		},
		{
			name:     "answer on left side of equals",
			question: intelligenceQuestion{Expected: "17"},
			response: "最终答案：17 = 3×5+2",
			wantPass: true,
		},
		{
			name:     "decimal tolerance",
			question: intelligenceQuestion{Expected: "7.5"},
			response: "最终答案：7.5度",
			wantPass: true,
		},
		{
			name:     "empty response",
			question: intelligenceQuestion{Expected: "5"},
			response: "",
			wantPass: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			passed, answer := judgeIntelligenceAnswer(tc.question, tc.response)
			require.Equal(t, tc.wantPass, passed, "answer=%q", answer)
		})
	}
}

func TestIntelligenceAnswerExtractionUsesLastMarker(t *testing.T) {
	slot := extractIntelligenceAnswerSlot("答案：3\n经过检查，最终答案：17。")
	require.Equal(t, "17", strings.TrimSpace(slot))
}
