package service

import (
	"math"
	"sort"
	"time"
)

// IntelligenceProbeSummary is the computed card payload for one target.
type IntelligenceProbeSummary struct {
	Total            int                      `json:"total"`
	Passed           int                      `json:"passed"`
	RecentRate       float64                  `json:"recent_rate"`
	DayTotal         int64                    `json:"day_total"`
	DayPassed        int64                    `json:"day_passed"`
	DayRate          float64                  `json:"day_rate"`
	EffectiveRate    float64                  `json:"effective_rate"`
	State            string                   `json:"state"`
	Score            *float64                 `json:"score"`
	AvgFirstTokenMs  float64                  `json:"avg_first_token_ms"`
	P95DurationMs    float64                  `json:"p95_duration_ms"`
	SlowestAvgMs     float64                  `json:"slowest_avg_ms"`
	CacheRate24h     *float64                 `json:"cache_rate_24h"`
	CacheRequests24h int64                    `json:"cache_requests_24h"`
	LatestQuestion   string                   `json:"latest_question"`
	Runs             []IntelligenceProbePoint `json:"runs"`
	// LatestDetection is the most recent reasoning detection for the target
	// (answered X/QuestionCount); nil when none recorded yet.
	LatestDetection *IntelligenceDetection `json:"latest_detection,omitempty"`
}

const (
	// IntelligenceRecentDetections 是状态机回看的检测轮数（每轮 50 题）。
	IntelligenceRecentDetections = 5
	// IntelligenceMinObserveDetections 少于该检测轮数时状态为观察中。
	IntelligenceMinObserveDetections = 2
	// IntelligenceConsecutiveFailureDetections 连续多少轮"错误题占多数"判请求异常。
	IntelligenceConsecutiveFailureDetections = 2
	// intelligenceDetectionErrorRatio 单轮错误题占比达到该值视为"错误轮"。
	intelligenceDetectionErrorRatio = 0.5
)

const (
	intelligenceScoreBaseWeight     = 40.0
	intelligenceScoreTTFTWeight     = 20.0
	intelligenceScoreDurationWeight = 15.0
	intelligenceScoreSlowestWeight  = 10.0
	intelligenceScoreCacheWeight    = 15.0

	intelligenceTTFTBestMs      = 2000.0
	intelligenceTTFTWorstMs     = 20000.0
	intelligenceDurationBestMs  = 10000.0
	intelligenceDurationWorstMs = 60000.0
	intelligenceSlowBestMs      = 30000.0
	intelligenceSlowWorstMs     = 90000.0
)

// summarizeIntelligenceProbes computes pass rates, state, speed metrics and
// composite service score from recent reasoning runs. runs must be ordered
// newest-first (as returned by the repository). The returned Runs slice is
// reversed to oldest-first for chart rendering.
func summarizeIntelligenceProbes(runs []IntelligenceProbeRun, dayStats IntelligenceProbeDayStats, cache *IntelligenceCacheRate, now time.Time) IntelligenceProbeSummary {
	summary := IntelligenceProbeSummary{
		DayTotal:  dayStats.Total,
		DayPassed: dayStats.Passed,
	}
	if len(runs) == 0 {
		summary.State = IntelligenceStateObserving
		summary.Runs = []IntelligenceProbePoint{}
		return summary
	}

	ordered := make([]IntelligenceProbeRun, len(runs))
	copy(ordered, runs)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].ID > ordered[j].ID
		}
		return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
	})

	total := len(ordered)
	passed := 0
	errorRuns := make([]bool, 0, 5)
	var durations []float64
	var ttfts []float64
	for i, run := range ordered {
		if run.Outcome == IntelligenceOutcomePass {
			passed++
		}
		if i < IntelligenceConsecutiveFailures {
			errorRuns = append(errorRuns, run.Outcome == IntelligenceOutcomeError)
		}
		if run.Outcome != IntelligenceOutcomeError {
			if run.DurationMs > 0 {
				durations = append(durations, float64(run.DurationMs))
			}
			if run.FirstTokenMs != nil && *run.FirstTokenMs > 0 {
				ttfts = append(ttfts, float64(*run.FirstTokenMs))
			}
		}
	}

	summary.Total = total
	summary.Passed = passed
	summary.RecentRate = float64(passed) / float64(total)
	if dayStats.Total > 0 {
		summary.DayRate = float64(dayStats.Passed) / float64(dayStats.Total)
	} else {
		summary.DayRate = summary.RecentRate
	}
	summary.EffectiveRate = math.Min(summary.RecentRate, summary.DayRate)

	consecutiveFailures := len(errorRuns) >= IntelligenceConsecutiveFailures
	if consecutiveFailures {
		for _, isError := range errorRuns {
			if !isError {
				consecutiveFailures = false
				break
			}
		}
	}
	switch {
	case consecutiveFailures:
		summary.State = IntelligenceStateRequestError
	case total < IntelligenceMinObserveRuns:
		summary.State = IntelligenceStateObserving
	case summary.EffectiveRate >= IntelligenceStableRate:
		summary.State = IntelligenceStateStable
	case summary.EffectiveRate >= IntelligenceFluctuatingRate:
		summary.State = IntelligenceStateFluctuating
	default:
		summary.State = IntelligenceStateRisky
	}

	summary.AvgFirstTokenMs = averageFloat(ttfts)
	summary.P95DurationMs = percentileFloat(durations, 0.95)
	summary.SlowestAvgMs = averageSlowest(durations, 3)

	if cache != nil && cache.Requests > 0 && cache.Denominator > 0 {
		rate := float64(cache.CacheRead) / float64(cache.Denominator)
		rate = clampFloat(rate, 0, 1)
		summary.CacheRate24h = &rate
		summary.CacheRequests24h = cache.Requests
	}

	score := computeIntelligenceScore(&summary)
	summary.Score = &score


	// Charts render oldest -> newest.
	chartRuns := make([]IntelligenceProbePoint, len(ordered))
	for i := range ordered {
		run := ordered[len(ordered)-1-i]
		chartRuns[i] = IntelligenceProbePoint{
			ID:           run.ID,
			Outcome:      run.Outcome,
			ErrorKind:    run.ErrorKind,
			ErrorMessage: run.ErrorMessage,
			FirstTokenMs: run.FirstTokenMs,
			DurationMs:   run.DurationMs,
			CreatedAt:    run.CreatedAt,
		}
	}
	summary.Runs = chartRuns
	return summary
}

// computeIntelligenceScore folds speed metrics, cache rate and the effective
// rate into the 0-100 composite service score.
func computeIntelligenceScore(summary *IntelligenceProbeSummary) float64 {
	ttftScore := clampFloat((intelligenceTTFTWorstMs-summary.AvgFirstTokenMs)/(intelligenceTTFTWorstMs-intelligenceTTFTBestMs), 0, 1) * intelligenceScoreTTFTWeight
	durationScore := clampFloat((intelligenceDurationWorstMs-summary.P95DurationMs)/(intelligenceDurationWorstMs-intelligenceDurationBestMs), 0, 1) * intelligenceScoreDurationWeight
	slowestScore := clampFloat((intelligenceSlowWorstMs-summary.SlowestAvgMs)/(intelligenceSlowWorstMs-intelligenceSlowBestMs), 0, 1) * intelligenceScoreSlowestWeight
	speedBase := intelligenceScoreBaseWeight + ttftScore + durationScore + slowestScore // max 85
	var preScore float64
	if summary.CacheRate24h != nil {
		preScore = speedBase + *summary.CacheRate24h*intelligenceScoreCacheWeight
	} else {
		// Cache rate is omitted when there were no real requests in 24h;
		// normalize the remaining 85 points back to 100.
		preScore = speedBase * 100 / (intelligenceScoreBaseWeight + intelligenceScoreTTFTWeight + intelligenceScoreDurationWeight + intelligenceScoreSlowestWeight)
	}
	return roundOneDecimal(clampFloat(preScore, 0, 100) * summary.EffectiveRate)
}

// applyDetectionSummary recomputes the pass-rate observations, state and score
// from detection rounds (each round = one batch of questions answered X/N).
// It is applied on top of summarizeIntelligenceProbes when at least one
// detection exists; run-only history keeps the legacy run-level numbers.
//
// State machine under the detection granularity:
//   - request_error: the trailing consecutive detections whose error-question
//     ratio reaches intelligenceDetectionErrorRatio number at least
//     IntelligenceConsecutiveFailureDetections rounds;
//   - observing: fewer than IntelligenceMinObserveDetections detections;
//   - stable / fluctuating / risky: pooled EffectiveRate thresholds unchanged.
func applyDetectionSummary(summary *IntelligenceProbeSummary, detections []IntelligenceDetection) {
	if summary == nil || len(detections) == 0 {
		return
	}
	total, correct := 0, 0
	var latest *IntelligenceDetection
	for _, d := range detections {
		// 防御性跳过在途检测：状态与列表只认已完成的轮次。
		if d.CompletedAt == nil {
			continue
		}
		if d.QuestionCount <= 0 {
			continue
		}
		total += d.QuestionCount
		correct += d.CorrectCount
		if latest == nil {
			copied := d
			latest = &copied
		}
	}
	if total <= 0 {
		return
	}
	summary.LatestDetection = latest
	summary.Total = total
	summary.Passed = correct
	rate := float64(correct) / float64(total)
	summary.RecentRate = rate
	if summary.DayTotal <= 0 {
		summary.DayRate = rate
	}
	summary.EffectiveRate = math.Min(rate, summary.DayRate)

	consecutiveBad := 0
	for _, d := range detections {
		if d.CompletedAt == nil {
			continue
		}
		if d.QuestionCount > 0 && float64(d.ErrorCount)/float64(d.QuestionCount) >= intelligenceDetectionErrorRatio {
			consecutiveBad++
			continue
		}
		break
	}
	switch {
	case consecutiveBad >= IntelligenceConsecutiveFailureDetections:
		summary.State = IntelligenceStateRequestError
	case len(detections) < IntelligenceMinObserveDetections:
		summary.State = IntelligenceStateObserving
	case summary.EffectiveRate >= IntelligenceStableRate:
		summary.State = IntelligenceStateStable
	case summary.EffectiveRate >= IntelligenceFluctuatingRate:
		summary.State = IntelligenceStateFluctuating
	default:
		summary.State = IntelligenceStateRisky
	}
	score := computeIntelligenceScore(summary)
	summary.Score = &score
}

func percentileFloat(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func averageFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func averageSlowest(values []float64, count int) float64 {
	if len(values) == 0 || count <= 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Sort(sort.Reverse(sort.Float64Slice(sorted)))
	if len(sorted) > count {
		sorted = sorted[:count]
	}
	return averageFloat(sorted)
}

func clampFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}
