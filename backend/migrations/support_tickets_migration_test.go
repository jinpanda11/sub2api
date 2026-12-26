package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func compactMigrationSQL(t *testing.T, name string) string {
	t.Helper()
	content, err := FS.ReadFile(name)
	require.NoError(t, err)
	return strings.Join(strings.Fields(string(content)), " ")
}

func TestSupportTicketMigrationsExistAndAreOrdered(t *testing.T) {
	names := []string{
		"255_support_tickets.sql",
		"256_support_ticket_attachments.sql",
		"257_ticket_email_outbox.sql",
	}
	previous := ""
	for _, name := range names {
		require.Greater(t, name, previous, "migrations must execute in lexical order")
		previous = name
		_, err := FS.ReadFile(name)
		require.NoError(t, err, "missing migration %s", name)
	}
}

func TestSupportTicketsMigrationFinalSchema(t *testing.T) {
	sql := compactMigrationSQL(t, "255_support_tickets.sql")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_tickets")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_ticket_messages")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_ticket_user_locks")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_ticket_rate_limits")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_ticket_views")
	require.Contains(t, sql, "UNIQUE (user_id, client_id)")
	// Final state: no unique (user_id, creation_day) constraint, ordinary index only.
	require.NotContains(t, sql, "support_tickets_user_day_unique")
	require.NotContains(t, sql, "UNIQUE (user_id, creation_day)")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_support_tickets_user_creation_day ON support_tickets (user_id, creation_day)")
	// Single-tenant deployment: no subsite column.
	require.NotContains(t, sql, "subsite_id")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
	require.Contains(t, sql, "support_ticket_messages_client_idx")
}

func TestSupportTicketAttachmentsMigration(t *testing.T) {
	sql := compactMigrationSQL(t, "256_support_ticket_attachments.sql")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s'")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS support_ticket_attachments")
	require.Contains(t, sql, "content_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif')")
	require.Contains(t, sql, "size_bytes BETWEEN 1 AND 5242880")
	require.Contains(t, sql, "width BETWEEN 1 AND 8192")
	require.Contains(t, sql, "height BETWEEN 1 AND 8192")
	require.Contains(t, sql, "char_length(sha256) = 64")
	require.Contains(t, sql, "(ticket_id IS NULL AND message_id IS NULL) OR (ticket_id IS NOT NULL AND message_id IS NOT NULL)")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
	require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")
	require.NotContains(t, strings.ToUpper(sql), "DROP ")
}

func TestTicketEmailOutboxMigration(t *testing.T) {
	sql := compactMigrationSQL(t, "257_ticket_email_outbox.sql")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s'")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS ticket_email_outbox")
	require.Contains(t, sql, "message_id BIGINT NOT NULL REFERENCES support_ticket_messages(id) ON DELETE CASCADE")
	require.Contains(t, sql, "UNIQUE (message_id)")
	require.Contains(t, sql, "attempts INTEGER NOT NULL DEFAULT 0")
	require.Contains(t, sql, "next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()")
	require.Contains(t, sql, "locked_until TIMESTAMPTZ")
	require.Contains(t, sql, "last_error TEXT NOT NULL DEFAULT ''")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_ticket_email_outbox_due")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
}
