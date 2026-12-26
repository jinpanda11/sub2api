package service

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIntelligenceRoundIsStableWithinTenMinutes(t *testing.T) {
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	roundA, questionA := intelligenceRound(base)
	roundB, questionB := intelligenceRound(base.Add(9*time.Minute + 59*time.Second))
	roundC, _ := intelligenceRound(base.Add(10 * time.Minute))

	require.Equal(t, roundA, roundB)
	require.Equal(t, questionA, questionB)
	require.NotEqual(t, roundA, roundC)
	require.NotEmpty(t, questionA.ID)
	require.Contains(t, intelligenceReasoningPromptFor(questionA), questionA.Prompt)
	require.Contains(t, intelligenceReasoningPromptFor(questionA), "最终答案")
}

func TestIntelligenceQuestionBankHasUniqueIDsAndAnswers(t *testing.T) {
	seen := map[string]bool{}
	for _, q := range intelligenceQuestions {
		require.NotEmpty(t, q.ID)
		require.NotEmpty(t, q.Prompt)
		require.NotEmpty(t, q.Expected)
		require.False(t, seen[q.ID], "duplicate question id %s", q.ID)
		seen[q.ID] = true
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
