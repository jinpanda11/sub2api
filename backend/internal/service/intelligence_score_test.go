package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func intelligenceIntPtr(v int) *int { return &v }

func makeRuns(total, passed int, durationMs, ttftMs int) []IntelligenceProbeRun {
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	runs := make([]IntelligenceProbeRun, 0, total)
	for i := 0; i < total; i++ {
		outcome := IntelligenceOutcomeWrong
		if i < passed {
			outcome = IntelligenceOutcomePass
		}
		runs = append(runs, IntelligenceProbeRun{
			ID:           int64(total - i),
			Outcome:      outcome,
			DurationMs:   durationMs + i*10,
			FirstTokenMs: intelligenceIntPtr(ttftMs),
			CreatedAt:    base.Add(time.Duration(total-i) * time.Minute),
		})
	}
	return runs
}

func TestSummarizeIntelligenceProbesStates(t *testing.T) {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

	t.Run("fewer than ten runs is observing", func(t *testing.T) {
		runs := makeRuns(5, 5, 4000, 900)
		summary := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 5, Passed: 5}, nil, now)
		require.Equal(t, IntelligenceStateObserving, summary.State)
		require.NotNil(t, summary.Score)
	})

	t.Run("stable requires both recent and day rate at 98 percent", func(t *testing.T) {
		runs := makeRuns(50, 50, 4000, 900)
		stable := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 100, Passed: 99}, nil, now)
		require.Equal(t, IntelligenceStateStable, stable.State)

		fluctuatingRuns := makeRuns(50, 48, 4000, 900) // 96%
		fluctuating := summarizeIntelligenceProbes(fluctuatingRuns, IntelligenceProbeDayStats{Total: 100, Passed: 100}, nil, now)
		require.Equal(t, IntelligenceStateFluctuating, fluctuating.State)

		riskyRuns := makeRuns(50, 44, 4000, 900) // 88%
		risky := summarizeIntelligenceProbes(riskyRuns, IntelligenceProbeDayStats{Total: 100, Passed: 100}, nil, now)
		require.Equal(t, IntelligenceStateRisky, risky.State)
	})

	t.Run("min of recent 50 and 24h rates drives state", func(t *testing.T) {
		runs := makeRuns(50, 50, 4000, 900)
		summary := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 100, Passed: 85}, nil, now)
		require.Equal(t, IntelligenceStateRisky, summary.State)
		require.InDelta(t, 0.85, summary.EffectiveRate, 1e-9)
	})

	t.Run("five consecutive request errors override state", func(t *testing.T) {
		runs := makeRuns(20, 20, 4000, 900)
		for i := 0; i < 5; i++ {
			runs[i].Outcome = IntelligenceOutcomeError
			runs[i].ErrorKind = "timeout"
		}
		summary := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 20, Passed: 20}, nil, now)
		require.Equal(t, IntelligenceStateRequestError, summary.State)
	})

	t.Run("wrong answers do not count as request errors", func(t *testing.T) {
		runs := makeRuns(20, 14, 4000, 900)
		summary := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 20, Passed: 14}, nil, now)
		require.NotEqual(t, IntelligenceStateRequestError, summary.State)
	})
}

func TestSummarizeIntelligenceProbesMetricsAndScore(t *testing.T) {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	runs := makeRuns(50, 50, 12000, 3000)
	// Error runs are excluded from speed metrics and carry no latency point.
	runs[0].Outcome = IntelligenceOutcomeError
	runs[0].ErrorKind = "timeout"
	runs[0].DurationMs = 90000
	runs[0].FirstTokenMs = nil

	day := IntelligenceProbeDayStats{Total: 50, Passed: 49}
	summary := summarizeIntelligenceProbes(runs, day, nil, now)
	require.Equal(t, 50, summary.Total)
	require.Equal(t, 49, summary.Passed)
	require.InDelta(t, 0.98, summary.RecentRate, 1e-9)
	require.Nil(t, summary.CacheRate24h)
	require.NotNil(t, summary.Score)
	require.Greater(t, summary.AvgFirstTokenMs, 0.0)
	require.Greater(t, summary.P95DurationMs, 0.0)
	require.LessOrEqual(t, *summary.Score, 100.0)
	require.GreaterOrEqual(t, *summary.Score, 0.0)

	// Chart runs are oldest first.
	require.True(t, summary.Runs[0].CreatedAt.Before(summary.Runs[len(summary.Runs)-1].CreatedAt))
	require.Len(t, summary.Runs, 50)

	cache := &IntelligenceCacheRate{Requests: 100, CacheRead: 40, Denominator: 100}
	withCache := summarizeIntelligenceProbes(runs, day, cache, now)
	require.NotNil(t, withCache.CacheRate24h)
	require.InDelta(t, 0.4, *withCache.CacheRate24h, 1e-9)
	require.NotNil(t, withCache.Score)

	// Cache with zero denominator is treated as unavailable.
	emptyCache := summarizeIntelligenceProbes(runs, day, &IntelligenceCacheRate{Requests: 10, CacheRead: 0, Denominator: 0}, now)
	require.Nil(t, emptyCache.CacheRate24h)
}

func TestIntelligenceScoreIsMultipliedByPassRate(t *testing.T) {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	allPass := summarizeIntelligenceProbes(makeRuns(50, 50, 12000, 3000), IntelligenceProbeDayStats{Total: 50, Passed: 50}, nil, now)
	halfPass := summarizeIntelligenceProbes(makeRuns(50, 25, 12000, 3000), IntelligenceProbeDayStats{Total: 50, Passed: 25}, nil, now)
	require.NotNil(t, allPass.Score)
	require.NotNil(t, halfPass.Score)
	require.InDelta(t, *allPass.Score*0.5, *halfPass.Score, 0.11)
}

func TestSummarizeEmptyRuns(t *testing.T) {
	summary := summarizeIntelligenceProbes(nil, IntelligenceProbeDayStats{}, nil, time.Now())
	require.Equal(t, IntelligenceStateObserving, summary.State)
	require.Nil(t, summary.Score)
	require.Empty(t, summary.Runs)
}

func TestIntelligenceScoreUsesEffectiveRate(t *testing.T) {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	allPass := summarizeIntelligenceProbes(makeRuns(50, 50, 12000, 3000), IntelligenceProbeDayStats{Total: 50, Passed: 50}, nil, now)
	lowDay := summarizeIntelligenceProbes(makeRuns(50, 50, 12000, 3000), IntelligenceProbeDayStats{Total: 50, Passed: 25}, nil, now)
	require.NotNil(t, allPass.Score)
	require.NotNil(t, lowDay.Score)
	require.InDelta(t, 0.5, lowDay.EffectiveRate, 1e-9)
	require.InDelta(t, *allPass.Score*0.5, *lowDay.Score, 0.11)
}
