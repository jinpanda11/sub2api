package service

import (
	"context"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/intelligenceiq"
	"github.com/stretchr/testify/require"
)

// TestReviewIntelligenceUserRunsExposeRawProbeDetails documents a visibility
// gap: /api/v1/intelligence/runs (authenticated user route) returns raw model
// output, expected answers and raw error messages, while /status strips those
// same fields for non-admin users.
// EXPECTED TO FAIL until ListTargetRunsForUser sanitizes the run details.
func TestReviewIntelligenceUserRunsExposeRawProbeDetails(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	user := &User{ID: 7, Role: RoleUser}
	userRepo := &fakeIntelligenceUserRepo{users: map[int64]*User{7: user}}
	groupRepo := &fakeIntelligenceGroupRepo{activeGroups: []Group{
		{ID: 5, Name: "public", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
	}}
	svc := NewIntelligenceService(repo, userRepo, &fakeIntelligenceAPIKeyRepo{}, groupRepo, nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return base }
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "m", Enabled: true}}
	repo.runs[1] = []IntelligenceProbeRun{{
		ID: 1, TargetID: 1, GroupID: 5, Model: "m", Kind: IntelligenceProbeKindReasoning,
		Outcome: IntelligenceOutcomeError, ErrorKind: "http", ErrorMessage: "HTTP 401: upstream said token sk-account-secret",
		ExpectedAnswer: "42", AnswerText: "raw answer", RawResponse: "raw upstream body with internal details",
		CreatedAt: base,
	}}

	details, err := svc.ListTargetRunsForUser(context.Background(), 7, 1, "reasoning", 10)
	require.NoError(t, err)
	require.Len(t, details, 1)
	require.Empty(t, details[0].RawResponse, "user-facing runs must not return raw model responses")
	require.Empty(t, details[0].ExpectedAnswer, "user-facing runs must not return probe expected answers")
	require.Empty(t, details[0].ErrorMessage, "user-facing runs must not return raw upstream error messages")
}

// TestReviewIntelligenceUserStatusHidesProbeErrorText checks the same
// sanitization gap in /intelligence/status for non-admin users.
// EXPECTED TO FAIL until sanitizeIntelligenceStatusForUser also scrubs
// Probe.Runs / AnimationRun error messages.
func TestReviewIntelligenceUserStatusHidesProbeErrorText(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	user := &User{ID: 7, Role: RoleUser}
	userRepo := &fakeIntelligenceUserRepo{users: map[int64]*User{7: user}}
	groupRepo := &fakeIntelligenceGroupRepo{activeGroups: []Group{
		{ID: 5, Name: "public", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
	}}
	svc := NewIntelligenceService(repo, userRepo, &fakeIntelligenceAPIKeyRepo{}, groupRepo, nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return base }
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "m", Enabled: true}}
	repo.runs[1] = []IntelligenceProbeRun{{
		ID: 1, TargetID: 1, GroupID: 5, Model: "m", Kind: IntelligenceProbeKindReasoning,
		Outcome: IntelligenceOutcomeError, ErrorKind: "http", ErrorMessage: "HTTP 401: upstream said token sk-account-secret",
		CreatedAt: base,
	}}

	status, err := svc.GetStatusForUser(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, status.Items, 1)
	for _, run := range status.Items[0].Probe.Runs {
		require.Empty(t, run.ErrorMessage, "user-facing status must not return raw upstream error messages")
	}
}

// TestReviewIntelligenceAnimationRejectsScriptStringFalsePositive shows that
// the JS animation detector matches identifiers inside string literals, so a
// static SVG containing the literal text "setTimeout(" is accepted as animated.
// EXPECTED TO FAIL until the detector checks real calls/animations.
func TestReviewIntelligenceAnimationRejectsScriptStringFalsePositive(t *testing.T) {
	raw := `<svg xmlns="http://www.w3.org/2000/svg"><script>const hint = "setTimeout( requestAnimationFrame(";</script><circle r="5"/></svg>`
	_, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(raw)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.False(t, hasAnimation, "string literals must not satisfy the animation check")
}

func TestReviewIntelligenceAnimationStillAcceptsRealAnimation(t *testing.T) {
	raw := `<svg xmlns="http://www.w3.org/2000/svg"><circle r="5"><animate attributeName="cx" values="0;10;0" dur="1s" repeatCount="indefinite"/></circle></svg>`
	_, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(raw)
	require.True(t, ok)
	require.True(t, hasSVG)
	require.True(t, hasAnimation)
}

func TestReviewIntelligenceFingerprintClassificationBoundaries(t *testing.T) {
	require.Equal(t, IntelligenceFingerprintUnknown,
		classifyIntelligenceFingerprint("gpt-4o", "  ", map[string]any{"confidence_reached": true}, nil))
	require.Equal(t, IntelligenceFingerprintInconclusive,
		classifyIntelligenceFingerprint("gpt-4o", "claude-sonnet-4-5", map[string]any{"confidence_reached": true}, []IntelligenceAuditProbe{{ID: "fingerprint", Status: "error"}}))
	require.Equal(t, IntelligenceFingerprintInconclusive,
		classifyIntelligenceFingerprint("gpt-4o", "claude-sonnet-4-5", map[string]any{"confidence_reached": true, "low_confidence": true}, nil))
	require.Equal(t, IntelligenceFingerprintInconclusive,
		classifyIntelligenceFingerprint("gpt-4o", "claude-sonnet-4-5", map[string]any{"confidence_reached": false}, nil))
	require.Equal(t, IntelligenceFingerprintInconclusive,
		classifyIntelligenceFingerprint("gpt-4o", "claude-sonnet-4-5", map[string]any{"top_prob": 0.8999}, nil))
	require.Equal(t, IntelligenceFingerprintMismatch,
		classifyIntelligenceFingerprint("gpt-4o", "claude-sonnet-4-5", map[string]any{"top_prob": 0.90}, nil))
	require.Equal(t, IntelligenceFingerprintMatch,
		classifyIntelligenceFingerprint("anthropic/claude-sonnet-4-5-20250929", "Claude-Sonnet-4.5", map[string]any{"confidence_reached": true}, nil))
	require.Equal(t, IntelligenceFingerprintMatch,
		classifyIntelligenceFingerprint("openai/gpt-4o-2024-08-06", "gpt-4o", map[string]any{"confidence_reached": true}, nil))
	require.Equal(t, "claude-4-5", normalizeIntelligenceModel("  anthropic/claude-4.5  "))
}

func TestReviewIntelligenceAuditBaseURLBoundaryValidation(t *testing.T) {
	valid := []string{
		"https://public.example.com",
		"https://public.example.com/audit",
		"http://localhost:3000",
		"http://127.0.0.1:8080",
		"http://[::1]:8080",
		"https://8.8.8.8",
	}
	for _, raw := range valid {
		require.NoErrorf(t, validateIntelligenceAuditBaseURL(raw), "expected valid: %s", raw)
	}
	invalid := []string{
		"",
		"public.example.com",
		"http://public.example.com",
		"ftp://public.example.com",
		"https://user:pass@public.example.com",
		"https://public.example.com?x=1",
		"https://public.example.com#frag",
		"https://10.0.0.1",
		"https://192.168.1.1",
		"https://169.254.169.254",
		"https://[fc00::1]",
		"https://[fe80::1]",
		"https://[fe80::1%25eth0]",
	}
	for _, raw := range invalid {
		require.Errorf(t, validateIntelligenceAuditBaseURL(raw), "expected invalid: %s", raw)
	}
}

func TestReviewIntelligenceJudgeHalfCreditDoesNotPass(t *testing.T) {
	found := false
	for seed := int64(0); seed < 300 && !found; seed++ {
		q := intelligenceiq.GenSocks(rand.New(rand.NewSource(seed)))
		var counts []int
		p := 0
		for _, tag := range q.Tags {
			body, ok := strings.CutPrefix(tag, "实例:")
			if !ok {
				continue
			}
			parts := strings.SplitN(body, ":", 2)
			if len(parts) != 2 {
				continue
			}
			for _, raw := range strings.Split(parts[0], ",") {
				n, err := strconv.Atoi(raw)
				if err != nil {
					counts = nil
					break
				}
				counts = append(counts, n)
			}
			p, _ = strconv.Atoi(parts[1])
		}
		if len(counts) == 0 || p <= 0 {
			continue
		}
		formula := 2*p + len(counts) - 1
		earned, half, _ := intelligenceiq.Judge(q, "最终答案: "+strconv.Itoa(formula))
		if !half || earned >= q.MaxScore {
			continue
		}
		found = true
		question := intelligenceQuestion{ID: q.ID, Prompt: q.Prompt, Expected: q.Answer, Chanshui: &q}
		passed, _ := judgeIntelligenceProbeAnswer(question, "最终答案: "+strconv.Itoa(formula))
		require.False(t, passed, "half credit must not mark the probe as passed")
		passed, _ = judgeIntelligenceProbeAnswer(question, "最终答案: "+q.Answer)
		require.True(t, passed, "canonical answer must mark the probe as passed")
	}
	require.True(t, found, "no half-credit socks question found in 300 seeds")
}
