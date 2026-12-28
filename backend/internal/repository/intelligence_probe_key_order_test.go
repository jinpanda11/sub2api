package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// TestFindIntelligenceProbeAPIKeySelectsLatestActiveKey locks the selection
// semantics of the probe-key lookup: only active, non-deleted, unexpired keys
// of the reserved probe user are eligible, and the newest key (ORDER BY k.id
// DESC) wins so that rotation does not keep resurrecting an older key.
func TestFindIntelligenceProbeAPIKeySelectsLatestActiveKey(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := &intelligenceRepository{db: db}
	expires := time.Now().Add(6 * time.Hour)
	rows := sqlmock.NewRows([]string{"id", "key", "expires_at"}).
		AddRow(42, "sk-intel-newest", expires)
	mock.ExpectQuery(`k\.status = 'active' AND k\.deleted_at IS NULL\s+AND k\.expires_at IS NOT NULL AND k\.expires_at > NOW\(\)\s+ORDER BY k\.id DESC\s+LIMIT 1`).
		WithArgs(
			service.IntelligenceProbeUserEmail,
			service.IntelligenceProbeUsername,
			service.IntelligenceProbeUserMarker,
			int64(5),
			"__intelligence_probe__:g5",
		).
		WillReturnRows(rows)

	id, key, exp, found, err := repo.FindIntelligenceProbeAPIKey(context.Background(), 5)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(42), id)
	require.Equal(t, "sk-intel-newest", key)
	require.Equal(t, expires.Unix(), exp.Unix())
	require.NoError(t, mock.ExpectationsWereMet())
}
