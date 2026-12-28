package repository

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// nullRunColumns are the 17 columns of the full probe-run scanners.
var nullRunColumns = []string{
	"id", "target_id", "group_id", "model", "kind", "question_id", "question_prompt", "outcome",
	"error_kind", "error_message", "answer_text", "expected_answer", "raw_response",
	"first_token_ms", "duration_ms", "detection_id", "created_at",
}

// statusRunColumns are the 14 columns of the buildStatus-style run queries.
var statusRunColumns = []string{
	"id", "target_id", "group_id", "model", "kind", "question_id", "question_prompt", "outcome",
	"error_kind", "error_message", "first_token_ms", "duration_ms", "detection_id", "created_at",
}

func newMockDB(t *testing.T) (*intelligenceRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &intelligenceRepository{db: db}, mock
}

// TestProbeRunQueriesTolerateNullDetectionID locks the v1.1.7 hotfix: historical
// rows (and every animation row) carry detection_id IS NULL and must scan into
// DetectionID == 0 instead of failing the intelligence status page with
// "converting NULL to int64 is unsupported".
func TestProbeRunQueriesTolerateNullDetectionID(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)

	t.Run("GetLatestIntelligenceProbeRuns", func(t *testing.T) {
		repo, mock := newMockDB(t)
		mock.ExpectQuery(`(?s)SELECT DISTINCT ON \(r\.target_id\)`).
			WillReturnRows(sqlmock.NewRows(statusRunColumns).AddRow(
				int64(9), int64(1), int64(5), "gpt-x", "animation", "q1", "prompt", "pass",
				"", "", nil, int64(120), nil, now))
		got, err := repo.GetLatestIntelligenceProbeRuns(ctx, []int64{1}, "animation")
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, int64(0), got[1].DetectionID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListIntelligenceStatusProbeRuns mixed null", func(t *testing.T) {
		repo, mock := newMockDB(t)
		rows := sqlmock.NewRows(statusRunColumns)
		rows.AddRow(int64(1), int64(1), int64(5), "gpt-x", "reasoning", "q1", "p", "pass",
			"", "", nil, int64(100), int64(77), now)
		rows.AddRow(int64(2), int64(1), int64(5), "gpt-x", "reasoning", "q2", "p", "wrong",
			"", "", nil, int64(200), nil, now.Add(time.Minute))
		mock.ExpectQuery(`(?s)ROW_NUMBER\(\) OVER`).WillReturnRows(rows)
		got, err := repo.ListIntelligenceStatusProbeRuns(ctx, []int64{1}, "reasoning", 10)
		require.NoError(t, err)
		require.Len(t, got[1], 2)
		require.Equal(t, int64(77), got[1][0].DetectionID)
		require.Equal(t, int64(0), got[1][1].DetectionID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("scanIntelligenceProbeRun via ListRecentIntelligenceProbeRuns", func(t *testing.T) {
		repo, mock := newMockDB(t)
		mock.ExpectQuery(`(?s)FROM intelligence_probe_runs r`).
			WillReturnRows(sqlmock.NewRows(nullRunColumns).AddRow(
				int64(3), int64(1), int64(5), "gpt-x", "reasoning", "q1", "prompt", "pass",
				"", "", "answer", "17", "raw", nil, int64(90), nil, now))
		got, err := repo.ListRecentIntelligenceProbeRuns(ctx, 1, "reasoning", 10)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, int64(0), got[0].DetectionID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// TestInsertIntelligenceProbeRunNullDetectionBinding asserts the INSERT writes SQL
// NULL (NULLIF($15,0)) when DetectionID is zero (animation rows, probe_key error
// rows, detection-create-failure fallback) and the real id otherwise, so the
// foreign key to intelligence_probe_detections never receives 0.
func TestInsertIntelligenceProbeRunNullDetectionBinding(t *testing.T) {
	ctx := context.Background()

	t.Run("zero becomes NULL binding", func(t *testing.T) {
		repo, mock := newMockDB(t)
		args := []driver.Value{
			int64(1), int64(5), "gpt-x", "animation", "pelican", "prompt", "pass",
			"", "", "SVG", "", "", nil, int64(120), int64(0),
		}
		mock.ExpectQuery(`(?s)NULLIF\(\$15, 0\)`).WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(50), time.Now()))
		id, err := repo.InsertIntelligenceProbeRun(ctx, &service.IntelligenceProbeRun{
			TargetID: int64(1), GroupID: int64(5), Model: "gpt-x", Kind: "animation",
			QuestionID: "pelican", QuestionPrompt: "prompt", Outcome: "pass",
			AnswerText: "SVG", DurationMs: 120, DetectionID: 0,
		})
		require.NoError(t, err)
		require.Equal(t, int64(50), id)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("non-zero passes through", func(t *testing.T) {
		repo, mock := newMockDB(t)
		args := []driver.Value{
			int64(1), int64(5), "gpt-x", "reasoning", "11:1:Q1", "prompt", "pass",
			"", "", "answer", "17", "raw", nil, int64(90), int64(77),
		}
		mock.ExpectQuery(`(?s)INSERT INTO intelligence_probe_runs`).WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(51), time.Now()))
		id, err := repo.InsertIntelligenceProbeRun(ctx, &service.IntelligenceProbeRun{
			TargetID: int64(1), GroupID: int64(5), Model: "gpt-x", Kind: "reasoning",
			QuestionID: "11:1:Q1", QuestionPrompt: "prompt", Outcome: "pass",
			AnswerText: "answer", ExpectedAnswer: "17", RawResponse: "raw",
			DurationMs: 90, DetectionID: 77,
		})
		require.NoError(t, err)
		require.Equal(t, int64(51), id)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
