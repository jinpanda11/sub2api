//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func detectionRunSet(correct, wrong, errs int) []IntelligenceDetection {
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	done := now.Add(time.Minute)
	return []IntelligenceDetection{
		{ID: 2, TargetID: 1, QuestionCount: 50, CorrectCount: correct, WrongCount: wrong, ErrorCount: errs, CreatedAt: now, CompletedAt: &done},
		{ID: 1, TargetID: 1, QuestionCount: 50, CorrectCount: correct, WrongCount: wrong, ErrorCount: errs, CreatedAt: now.Add(-time.Hour), CompletedAt: &done},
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
	// 聚合分母必须等于实际明细行数（题集生成可能少于名义 50）。
	require.Equal(t, len(repo.runs[1]), det.QuestionCount)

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

// TestGetStatusSkipsInProgressDetection locks that in-flight detection rows
// (CompletedAt nil) never participate in status aggregation or listings: the
// newest COMPLETED detection becomes LatestDetection and totals exclude the
// in-flight row.
func TestGetStatusSkipsInProgressDetection(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "gpt-6.3-astra", Enabled: true}}
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{users: map[int64]*User{7: {ID: 7, Role: RoleAdmin}}},
		&fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}},
		nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC) }

	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	completedOld := time.Now().Add(-2 * time.Hour)
	completedNew := now.Add(-time.Minute)
	ctx := context.Background()
	idOld, err := repo.CreateIntelligenceDetection(ctx, &IntelligenceDetection{
		TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning,
		QuestionCount: 50, CreatedAt: completedOld,
	})
	require.NoError(t, err)
	require.NoError(t, repo.FinishIntelligenceDetection(ctx, idOld, 50, 0, 0, 90000, completedNew))
	idNew, err := repo.CreateIntelligenceDetection(ctx, &IntelligenceDetection{
		TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning,
		QuestionCount: 50, CreatedAt: completedNew,
	})
	require.NoError(t, err)
	require.NoError(t, repo.FinishIntelligenceDetection(ctx, idNew, 50, 0, 0, 91000, now))
	// In-flight row created last (max ID) but not completed.
	inFlight, err := repo.CreateIntelligenceDetection(ctx, &IntelligenceDetection{
		TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning,
		QuestionCount: 50, CreatedAt: now,
	})
	require.NoError(t, err)
	require.Greater(t, inFlight, idNew)

	status, err := svc.GetStatus(ctx)
	require.NoError(t, err)
	require.Len(t, status.Items, 1)
	probe := status.Items[0].Probe
	require.NotNil(t, probe.LatestDetection)
	require.Equal(t, idNew, probe.LatestDetection.ID, "LatestDetection must be the newest completed detection")
	require.Equal(t, 100, probe.Total)
	require.Equal(t, 100, probe.Passed)
	require.NotEqual(t, IntelligenceStateObserving, probe.State)
	require.NotEqual(t, IntelligenceStateRisky, probe.State)

	listed, err := svc.ListTargetDetections(ctx, 1, 20)
	require.NoError(t, err)
	for _, d := range listed {
		require.NotNil(t, d.CompletedAt)
		require.NotEqual(t, inFlight, d.ID)
	}
	userListed, err := svc.ListTargetDetectionsForUser(ctx, 7, 1, 20)
	require.NoError(t, err)
	for _, d := range userListed {
		require.NotNil(t, d.CompletedAt)
		require.Empty(t, d.Model)
	}
}

// TestRunLightProbeDetectionConcurrencyCap verifies the detection-level slot
// is a non-blocking try-acquire: with more due targets than capacity, the extra
// callers return without creating detection rows or advancing their schedule;
// once a slot frees up a later call succeeds. Both semaphores drain afterwards.
func TestRunLightProbeDetectionConcurrencyCap(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"最终答案: definitely-wrong"}}]}`)
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)

	const targets = 4
	var wg sync.WaitGroup
	for i := 0; i < targets; i++ {
		target := IntelligenceProbeTarget{
			ID: int64(i + 1), GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
			IntervalSeconds: 600,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.RunLightProbe(context.Background(), target)
		}()
	}
	wg.Wait()

	require.LessOrEqual(t, len(repo.detectionOrder), intelligenceMaxConcurrentDetections,
		"detection-level try-acquire must cap concurrent detections")

	ranTargets := map[int64]bool{}
	for _, id := range repo.detectionOrder {
		det := repo.detections[id]
		require.NotNil(t, det)
		require.NotNil(t, det.CompletedAt)
		require.Equal(t, len(repo.runs[det.TargetID]), det.QuestionCount)
		ranTargets[det.TargetID] = true
	}
	skipped := int64(0)
	for i := 0; i < targets; i++ {
		id := int64(i + 1)
		if ranTargets[id] {
			continue
		}
		require.Empty(t, repo.runs[id], "target %d without a detection slot must not produce runs", id)
		require.Zero(t, repo.markedProbeRuns[id], "target %d without a slot must not advance its schedule", id)
		if skipped == 0 {
			skipped = id
		}
	}

	// Slots are free again now: a later round can run the skipped target.
	if skipped > 0 {
		svc.RunLightProbe(context.Background(), IntelligenceProbeTarget{
			ID: skipped, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra", IntervalSeconds: 600,
		})
		require.True(t, ranTargets[skipped] || len(repo.detectionOrder) > 0)
		found := false
		for _, id := range repo.detectionOrder {
			if repo.detections[id].TargetID == skipped {
				found = true
				require.NotNil(t, repo.detections[id].CompletedAt)
			}
		}
		require.True(t, found, "skipped target must run once a slot is free")
		require.Equal(t, 1, repo.markedProbeRuns[skipped])
	}
	require.Zero(t, len(intelligenceDetectionSem))
	require.Zero(t, len(intelligenceProbeRequestSem))
}

// TestRunLightProbeCancelledContextDoesNotLeakSlots checks a cancelled context
// stops before any detection work and leaves both semaphores drained.
func TestRunLightProbeCancelledContextDoesNotLeakSlots(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"最终答案: x"}}]}`)
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.RunLightProbe(ctx, IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "m", IntervalSeconds: 600})

	require.Empty(t, repo.detectionOrder)
	require.Empty(t, repo.runs[1])
	require.Zero(t, len(intelligenceDetectionSem))
	require.Zero(t, len(intelligenceProbeRequestSem))
}
