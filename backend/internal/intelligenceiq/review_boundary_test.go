package intelligenceiq

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

// TestReviewBatteryIsSelfConsistent verifies every generated question can be
// answered with its own canonical Answer and judged as full credit across
// many seeds, and that the paper always sums to 100 points.
func TestReviewBatteryIsSelfConsistent(t *testing.T) {
	for seed := int64(0); seed < 500; seed++ {
		r := rand.New(rand.NewSource(seed))
		battery := GenerateBattery(r)
		if len(battery) != 9 {
			t.Fatalf("seed %d: battery len = %d, want 9", seed, len(battery))
		}
		sum := 0
		seenEncoding := map[Encoding]int{}
		for _, q := range battery {
			sum += q.MaxScore
			if strings.TrimSpace(q.Prompt) == "" || strings.TrimSpace(q.Answer) == "" {
				t.Fatalf("seed %d q=%s: empty prompt or answer", seed, q.ID)
			}
			for _, tag := range q.Tags {
				switch tag {
				case EncodingTag(EncodingURL):
					seenEncoding[EncodingURL]++
				case EncodingTag(EncodingHex):
					seenEncoding[EncodingHex]++
				case EncodingTag(EncodingBase64):
					seenEncoding[EncodingBase64]++
				}
			}
			earned, half, tags := Judge(q, "最终答案: "+q.Answer)
			if half || earned < q.MaxScore {
				t.Fatalf("seed %d q=%s answer=%q earned=%d/%d half=%v tags=%v",
					seed, q.ID, q.Answer, earned, q.MaxScore, half, tags)
			}
			if _, err := DecodePrompt(q.Prompt); err != nil {
				t.Fatalf("seed %d q=%s: canonical prompt is not decodable: %v", seed, q.ID, err)
			}
		}
		if sum != 100 {
			t.Fatalf("seed %d: total max score = %d, want 100", seed, sum)
		}
		if seenEncoding[EncodingURL] != 3 || seenEncoding[EncodingHex] != 3 || seenEncoding[EncodingBase64] != 3 {
			t.Fatalf("seed %d: unbalanced encodings: %v", seed, seenEncoding)
		}
	}
}

func TestReviewBatteryGenerationIsFast(t *testing.T) {
	start := time.Now()
	for seed := int64(0); seed < 50; seed++ {
		GenerateBattery(rand.New(rand.NewSource(seed)))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("50 batteries took %s; probe round generation may block the runner", elapsed)
	}
}

func TestReviewExtractAnswerUsesLastSlotAndStripsMarkdown(t *testing.T) {
	slot, _ := ExtractAnswer("先猜 答案：3\n重新计算后\n最终答案：**17**")
	if slot != "17" {
		t.Fatalf("slot = %q, want 17", slot)
	}
	slot, _ = ExtractAnswer("```\n最终答案: 42\n```")
	if slot != "42" {
		t.Fatalf("fenced slot = %q, want 42", slot)
	}
}

func TestReviewJudgeRejectsWrongSlotDespiteCorrectNumberInTail(t *testing.T) {
	q := Question{ID: "Q1", MaxScore: 10, Answer: "3"}
	earned, half, _ := Judge(q, "计算得到 3\n最终答案：4")
	if earned != 0 || half {
		t.Fatalf("wrong slot judged earned=%d half=%v, want 0/false", earned, half)
	}
}

func TestReviewScoreExcludesHalfCreditFromNumerator(t *testing.T) {
	res := Score([]QItem{
		{ID: "a", Max: 12, Earned: 12},
		{ID: "b", Max: 12, Earned: 6, Half: true, Tags: []string{"替代建模"}},
	})
	if res.Max != 24 {
		t.Fatalf("Max = %d, want 24", res.Max)
	}
	if res.Score != 50 {
		t.Fatalf("Score = %d, want 50 (half credit must not enter numerator)", res.Score)
	}
}

func TestReviewDecodePromptRejectsMalformedInput(t *testing.T) {
	cases := []string{
		"",
		"plain text without blocks",
		"[URL]\n%zz\n[/URL]",
		"[HEX]\n0\n[/HEX]",
		"[BASE64]\n***\n[/BASE64]",
		"[URL]\nunclosed",
	}
	for _, raw := range cases {
		if _, err := DecodePrompt(raw); err == nil {
			t.Errorf("DecodePrompt(%q) = nil error, want error", raw)
		}
	}
}
