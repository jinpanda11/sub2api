package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	ticketpkg "github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

func TestProcessPendingEmailClaimsBeforeDeliveryAndDeletesOnSuccess(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox`).
		WillReturnRows(rowsWithColumns([]string{"id", "ticket_id", "message_id", "attempts"}, int64(17), int64(10), int64(17), 0))
	mock.ExpectExec(`UPDATE ticket_email_outbox SET locked_until = clock_timestamp\(\) \+ \(\$2 \* INTERVAL '1 second'\)`).
		WithArgs(int64(17), 60).WillReturnResult(resultOne())
	mock.ExpectCommit()
	delivered := false
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ticket_email_outbox WHERE id = \$1`).
		WithArgs(int64(17)).WillReturnResult(resultOne())
	mock.ExpectCommit()
	processed, err := repo.ProcessPendingEmail(context.Background(), func(_ context.Context, ticketID, messageID int64) error {
		delivered = true
		require.Equal(t, int64(10), ticketID)
		require.Equal(t, int64(17), messageID)
		return nil
	})
	require.NoError(t, err)
	require.True(t, processed)
	require.True(t, delivered)
}

func TestProcessPendingEmailKeepsFailedJobForBackoffAndRecordsLastError(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox`).
		WillReturnRows(rowsWithColumns([]string{"id", "ticket_id", "message_id", "attempts"}, int64(17), int64(10), int64(17), 2))
	mock.ExpectExec(`UPDATE ticket_email_outbox SET locked_until`).WithArgs(int64(17), 60).WillReturnResult(resultOne())
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE ticket_email_outbox\s+SET attempts = \$2, next_attempt_at = clock_timestamp\(\) \+ \(\$3 \* INTERVAL '1 second'\),\s+locked_until = NULL, last_error = \$4, updated_at = clock_timestamp\(\)\s+WHERE id = \$1`).
		WithArgs(int64(17), 3, 240, sqlmock.AnyArg()).WillReturnResult(resultOne())
	mock.ExpectCommit()
	processed, err := repo.ProcessPendingEmail(context.Background(), func(context.Context, int64, int64) error {
		return errors.New("smtp unavailable")
	})
	require.NoError(t, err)
	require.True(t, processed)
}

func TestProcessPendingEmailCapsAttemptsAndBackoff(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox`).
		WillReturnRows(rowsWithColumns([]string{"id", "ticket_id", "message_id", "attempts"}, int64(17), int64(10), int64(17), 10))
	mock.ExpectExec(`UPDATE ticket_email_outbox SET locked_until`).WithArgs(int64(17), 60).WillReturnResult(resultOne())
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE ticket_email_outbox\s+SET attempts = \$2`).
		WithArgs(int64(17), 10, 3600, sqlmock.AnyArg()).WillReturnResult(resultOne())
	mock.ExpectCommit()
	processed, err := repo.ProcessPendingEmail(context.Background(), func(context.Context, int64, int64) error {
		return errors.New("smtp disabled")
	})
	require.NoError(t, err)
	require.True(t, processed)
}

func TestProcessPendingEmailDeletesJobWhenTicketNotFound(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox`).
		WillReturnRows(rowsWithColumns([]string{"id", "ticket_id", "message_id", "attempts"}, int64(17), int64(10), int64(17), 0))
	mock.ExpectExec(`UPDATE ticket_email_outbox SET locked_until`).WithArgs(int64(17), 60).WillReturnResult(resultOne())
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ticket_email_outbox WHERE id = \$1`).WithArgs(int64(17)).WillReturnResult(resultOne())
	mock.ExpectCommit()
	processed, err := repo.ProcessPendingEmail(context.Background(), func(context.Context, int64, int64) error {
		return ticketpkg.ErrTicketNotFound
	})
	require.NoError(t, err)
	require.True(t, processed)
}

func TestProcessPendingEmailIgnoresEmptyQueue(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox`).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	processed, err := repo.ProcessPendingEmail(context.Background(), func(context.Context, int64, int64) error {
		t.Fatal("must not deliver")
		return nil
	})
	require.NoError(t, err)
	require.False(t, processed)
}

func TestTicketEmailBackoffSchedule(t *testing.T) {
	require.Equal(t, 60, ticketEmailBackoffSeconds(1))
	require.Equal(t, 120, ticketEmailBackoffSeconds(2))
	require.Equal(t, 240, ticketEmailBackoffSeconds(3))
	require.Equal(t, 480, ticketEmailBackoffSeconds(4))
	require.Equal(t, 960, ticketEmailBackoffSeconds(5))
	require.Equal(t, 1920, ticketEmailBackoffSeconds(6))
	require.Equal(t, 3600, ticketEmailBackoffSeconds(7))
	require.Equal(t, 3600, ticketEmailBackoffSeconds(8))
	require.Equal(t, 3600, ticketEmailBackoffSeconds(10))
}

func rowsWithColumns(columns []string, values ...driver.Value) *sqlmock.Rows {
	return sqlmock.NewRows(columns).AddRow(values...)
}

func resultOne() sql.Result {
	return sqlmock.NewResult(0, 1)
}
