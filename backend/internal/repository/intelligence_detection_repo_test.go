package repository

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func newDetectionMock(t *testing.T) (*intelligenceRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &intelligenceRepository{db: db}, mock
}

func detectionRows(rows ...[]driver.Value) *sqlmock.Rows {
	mock := sqlmock.NewRows([]string{
		"id", "target_id", "group_id", "model", "kind", "seed", "question_count",
		"correct_count", "wrong_count", "error_count", "duration_ms", "created_at", "completed_at",
	})
	for _, row := range rows {
		mock.AddRow(row...)
	}
	return mock
}

var detectionTestTime = time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

// TestListRecentIntelligenceDetectionsSqlShape locks the detection-round query:
// completed-only filter, per-target window function and the limit parameter.
func TestListRecentIntelligenceDetectionsSqlShape(t *testing.T) {
	repo, mock := newDetectionMock(t)
	rows := detectionRows(
		[]driver.Value{int64(11), int64(1), int64(5), "m", "reasoning", int64(7), 50, 50, 0, 0, int64(9000), detectionTestTime, detectionTestTime},
		[]driver.Value{int64(9), int64(1), int64(5), "m", "reasoning", int64(3), 50, 42, 6, 2, int64(9100), detectionTestTime.Add(-time.Hour), detectionTestTime.Add(-time.Hour)},
		[]driver.Value{int64(12), int64(2), int64(5), "m", "reasoning", int64(8), 50, 0, 0, 0, int64(0), detectionTestTime, nil},
	)
	mock.ExpectQuery(`(?s)row_number\(\) OVER \(PARTITION BY d\.target_id.*d\.completed_at IS NOT NULL.*WHERE rn <= \$3`).
		WithArgs(sqlmock.AnyArg(), service.IntelligenceProbeKindReasoning, service.IntelligenceRecentDetections).
		WillReturnRows(rows)

	out, err := repo.ListRecentIntelligenceDetections(context.Background(), []int64{1, 2}, service.IntelligenceProbeKindReasoning, 0)
	require.NoError(t, err)
	require.Len(t, out[1], 2)
	require.Equal(t, int64(11), out[1][0].ID)
	require.NotNil(t, out[1][0].CompletedAt)
	require.Equal(t, int64(9), out[1][1].ID)
	// A row whose completed_at is NULL scans into a nil CompletedAt (the SQL
	// filter keeps such rows out in production; the scan stays safe either way).
	require.Len(t, out[2], 1)
	require.Nil(t, out[2][0].CompletedAt)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestListTargetDetectionsLimitsAndOrder locks default/capped limits, the
// newest-first order and the completed-only filter.
func TestListTargetDetectionsLimitsAndOrder(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    int
		wantArgs int
	}{
		{"default 20", 0, 20},
		{"explicit", 30, 30},
		{"cap 100", 500, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := newDetectionMock(t)
			mock.ExpectQuery(`(?s)d\.completed_at IS NOT NULL\s+ORDER BY d\.created_at DESC, d\.id DESC\s+LIMIT \$3`).
				WithArgs(int64(1), service.IntelligenceProbeKindReasoning, tc.wantArgs).
				WillReturnRows(detectionRows(
					[]driver.Value{int64(11), int64(1), int64(5), "m", "reasoning", int64(7), 50, 50, 0, 0, int64(9000), detectionTestTime, detectionTestTime},
				))
			out, err := repo.ListTargetDetections(context.Background(), 1, service.IntelligenceProbeKindReasoning, tc.input)
			require.NoError(t, err)
			require.Len(t, out, 1)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestListIntelligenceProbeRunsByDetectionSqlShape locks the detail query used
// by the expanded detection dialog: detection_id filter, id-ascending order
// and default/capped limits.
func TestListIntelligenceProbeRunsByDetectionSqlShape(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    int
		wantArgs int
	}{
		{"default 50", 0, 50},
		{"explicit", 10, 10},
		{"cap 200", 500, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := newDetectionMock(t)
			runRows := sqlmock.NewRows([]string{
				"id", "target_id", "group_id", "model", "kind", "question_id", "question_prompt", "outcome", "error_kind", "error_message",
				"answer_text", "expected_answer", "raw_response", "first_token_ms", "duration_ms", "detection_id", "created_at",
			}).AddRow(int64(101), int64(1), int64(5), "m", "reasoning", "11:1:Q1", "prompt", "pass", "", "",
				"17", "17", "raw", nil, int64(4200), int64(11), detectionTestTime)
			mock.ExpectQuery(`(?s)WHERE r\.detection_id = \$1.*ORDER BY r\.id ASC\s+LIMIT \$2`).
				WithArgs(int64(11), tc.wantArgs).
				WillReturnRows(runRows)
			out, err := repo.ListIntelligenceProbeRunsByDetection(context.Background(), 11, tc.input)
			require.NoError(t, err)
			require.Len(t, out, 1)
			require.Equal(t, int64(101), out[0].ID)
			require.Equal(t, int64(11), out[0].DetectionID)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestCreateAndFinishIntelligenceDetectionBindings locks the insert bindings
// (including seed/question_count) and the finish update bindings.
func TestCreateAndFinishIntelligenceDetectionBindings(t *testing.T) {
	repo, mock := newDetectionMock(t)
	mock.ExpectQuery(`(?s)INSERT INTO intelligence_probe_detections`).
		WithArgs(int64(1), int64(5), "gpt-x", "reasoning", int64(4242), 50).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
	id, err := repo.CreateIntelligenceDetection(context.Background(), &service.IntelligenceDetection{
		TargetID: 1, GroupID: 5, Model: "gpt-x", Kind: "reasoning", Seed: 4242, QuestionCount: 50,
	})
	require.NoError(t, err)
	require.Equal(t, int64(77), id)

	completed := detectionTestTime.Add(time.Minute)
	mock.ExpectExec(`(?s)UPDATE intelligence_probe_detections\s+SET correct_count = \$2, wrong_count = \$3, error_count = \$4, duration_ms = \$5,\s+completed_at = \$6`).
		WithArgs(int64(77), 40, 8, 2, int64(96000), completed).
		WillReturnResult(sqlmock.NewResult(1, 1))
	err = repo.FinishIntelligenceDetection(context.Background(), 77, 40, 8, 2, 96000, completed)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestPruneIntelligenceDataDeletesDetectionsBeforeRuns locks the cleanup order:
// stale audit jobs first, then detection aggregates, then their detail rows.
func TestPruneIntelligenceDataDeletesDetectionsBeforeRuns(t *testing.T) {
	repo, mock := newDetectionMock(t)
	before := detectionTestTime.Add(-72 * time.Hour)
	mock.ExpectExec(`(?s)UPDATE intelligence_audit_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)DELETE FROM intelligence_probe_detections WHERE created_at < \$1`).WithArgs(before).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)DELETE FROM intelligence_probe_runs WHERE created_at < \$1`).WithArgs(before).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)DELETE FROM intelligence_audit_results WHERE created_at < \$1`).WithArgs(before).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)DELETE FROM intelligence_audit_jobs WHERE completed_at IS NOT NULL AND completed_at < \$1`).WithArgs(before).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, repo.PruneIntelligenceData(context.Background(), before))
	require.NoError(t, mock.ExpectationsWereMet())
}
