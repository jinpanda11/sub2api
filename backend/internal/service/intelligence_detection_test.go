//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func detectionRunSet(correct, wrong, errs int) []IntelligenceDetection {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	return []IntelligenceDetection{
		{ID: 2, TargetID: 1, QuestionCount: 50, CorrectCount: correct, WrongCount: wrong, ErrorCount: errs, CreatedAt: now},
		{ID: 1, TargetID: 1, QuestionCount: 50, CorrectCount: correct, WrongCount: wrong, ErrorCount: errs, CreatedAt: now.Add(-time.Hour)},
	}
}

func summaryWithDetections(t *testing.T, dets []IntelligenceDetection) IntelligenceProbeSummary {
	t.Helper()
	runs := make([]IntelligenceProbeRun, 0, 10)
	for i := 0; i < 10; i++ {
		runs = append(runs, IntelligenceProbeRun{ID: int64(i), Outcome: IntelligenceOutcomePass, DurationMs: 5000, CreatedAt: time.Now()})
	}
	summary := summarizeIntelligenceProbes(runs, IntelligenceProbeDayStats{Total: 100, Passed: 100}, nil, time.Now())
	applyDetectionSummary(&summary, dets)
	return summary
}

// TestApplyDetectionSummaryStateBoundaries locks the state machine under the
// detection granularity (one observation point = one 50-question round).
func TestApplyDetectionSummaryStateBoundaries(t *testing.T) {
	// A single detection never leaves 'observing'.
	single := summaryWithDetections(t, detectionRunSet(49, 1, 0)[:1])
	require.Equal(t, IntelligenceStateObserving, single.State)
	require.NotNil(t, single.LatestDetection)
	require.Equal(t, int64(2), single.LatestDetection.ID)

	// Two consecutive error-majority detections -> request_error.
	bad := summaryWithDetections(t, detectionRunSet(10, 10, 30))
	require.Equal(t, IntelligenceStateRequestError, bad.State)

	// Pooled rates drive stable / fluctuating / risky with unchanged thresholds.
	stable := summaryWithDetections(t, detectionRunSet(50, 0, 0))
	require.Equal(t, IntelligenceStateStable, stable.State)
	require.InDelta(t, 1.0, stable.RecentRate, 1e-9)
	fluctuating := summaryWithDetections(t, detectionRunSet(46, 4, 0))
	require.Equal(t, IntelligenceStateFluctuating, fluctuating.State)
	risky := summaryWithDetections(t, detectionRunSet(25, 25, 0))
	require.Equal(t, IntelligenceStateRisky, risky.State)

	// Aggregate numbers are pooled across the window and consistency holds.
	require.Equal(t, 100, stable.Total)
	require.Equal(t, 100, stable.Passed)
	require.NotNil(t, stable.Score)

	// No detections recorded -> legacy run-level summary untouched.
	legacy := summarizeIntelligenceProbes(nil, IntelligenceProbeDayStats{}, nil, time.Now())
	before := legacy.State
	applyDetectionSummary(&legacy, nil)
	require.Equal(t, before, legacy.State)
	require.Nil(t, legacy.LatestDetection)
}

// TestRunLightProbePartialFailureDetectionFlow drives one 50-question
// detection against a stubbed gateway that fails the first half of the
// requests: every question still produces a detail row linked to the
// detection, and the aggregate tally matches the detail rows exactly.
func TestRunLightProbePartialFailureDetectionFlow(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)

	var arrived atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := arrived.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 25 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"error":{"message":"upstream exploded"}}`)
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{"content": "思考完成\n最终答案: definitely-wrong"},
			}},
		})
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)

	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra", IntervalSeconds: 600,
	}
	svc.RunLightProbe(context.Background(), target)

	require.Len(t, repo.runs[1], IntelligenceDetectionQuestionCount)
	require.Len(t, repo.detectionOrder, 1)
	det := repo.detections[repo.detectionOrder[0]]
	require.NotNil(t, det.CompletedAt)
	require.Equal(t, IntelligenceDetectionQuestionCount, det.QuestionCount)
	require.Equal(t, 25, det.ErrorCount)
	require.Equal(t, det.CorrectCount+det.WrongCount+det.ErrorCount, det.QuestionCount)

	// Aggregate must equal a recount of the detail rows.
	correct, wrong, errs := 0, 0, 0
	for _, run := range repo.runs[1] {
		switch run.Outcome {
		case IntelligenceOutcomePass:
			correct++
		case IntelligenceOutcomeWrong:
			wrong++
		default:
			errs++
		}
		require.Equal(t, det.ID, run.DetectionID)
	}
	require.Equal(t, det.CorrectCount, correct)
	require.Equal(t, det.WrongCount, wrong)
	require.Equal(t, det.ErrorCount, errs)

}