package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	ticketpkg "github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

type ticketFlowUsers struct {
	byID  map[int64]*ticketpkg.UserAccount
	admin *ticketpkg.UserAccount
}

func (u *ticketFlowUsers) GetByID(_ context.Context, id int64) (*ticketpkg.UserAccount, error) {
	return u.byID[id], nil
}

func (u *ticketFlowUsers) GetFirstAdmin(context.Context) (*ticketpkg.UserAccount, error) {
	return u.admin, nil
}

type ticketFlowSettings struct {
	values map[string]string
}

func (s *ticketFlowSettings) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := s.values[key]; ok {
		return value, nil
	}
	return "", ticketpkg.ErrSettingNotFound
}

type ticketFlowSender struct {
	settings *ticketFlowSettings
	sent     []ticketpkg.EmailSendInput
}

func (s *ticketFlowSender) ResolveRecipientLocale(context.Context, int64, string) string {
	return ticketpkg.EmailLocaleChinese
}

func (s *ticketFlowSender) HasSubsiteResolver() bool { return false }

func (s *ticketFlowSender) ResolveSubsiteOriginByUserID(context.Context, int64) (string, bool) {
	return "", false
}

func (s *ticketFlowSender) SettingReader() ticketpkg.SettingReader { return s.settings }

func (s *ticketFlowSender) Send(_ context.Context, input ticketpkg.EmailSendInput) error {
	s.sent = append(s.sent, input)
	return nil
}

func (s *ticketFlowSender) IsReceiptError(error) bool { return false }

// TestSendTicketEmailRealRepositoryRoutesUserMessagesToAdminNotify covers the
// upstream bug where EmailConversation rejected non-admin reply boundaries and
// silently dropped ticket.admin_notify jobs.
func TestSendTicketEmailRealRepositoryRoutesUserMessagesToAdminNotify(t *testing.T) {
	for _, tc := range []struct {
		name          string
		authorRole    string
		messageID     int64
		wantEvent     string
		wantRecipient string
	}{
		{"user reply", "user", 60, ticketpkg.EmailEventTicketAdminNotify, "support@example.test"},
		{"user new ticket message", "user", 1, ticketpkg.EmailEventTicketAdminNotify, "support@example.test"},
		{"admin reply", "admin", 60, ticketpkg.EmailEventTicketReply, "customer@example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := ticketSQLMock(t)
			ticketExpectLookup(mock, ticketSQLRows("open", 60), false, true)
			rows := sqlmock.NewRows([]string{"id", "ticket_id", "author_id", "author_role", "author_name", "content", "kind", "event_type", "event_data", "created_at"}).
				AddRow(tc.messageID, 10, 7, tc.authorRole, "Author", "need help", "reply", "", []byte("{}"), ticketSQLTime)
			mock.ExpectQuery(`WHERE m.ticket_id = \$1 AND m.id <= \$2 ORDER BY m.id ASC`).
				WithArgs(int64(10), tc.messageID).WillReturnRows(rows)

			users := &ticketFlowUsers{
				byID: map[int64]*ticketpkg.UserAccount{
					7: {ID: 7, Email: "customer@example.test", Username: "customer", Active: true},
				},
				admin: &ticketpkg.UserAccount{ID: 1, Email: "admin@example.test", Username: "Admin", Active: true, Admin: true},
			}
			sender := &ticketFlowSender{settings: &ticketFlowSettings{values: map[string]string{
				ticketpkg.SettingKeyTicketAdminEmail: "support@example.test",
				ticketpkg.SettingKeyFrontendURL:      "https://console.example.test",
			}}}
			svc := ticketpkg.NewTicketService(repo, users)
			svc.SetEmailSender(sender)
			err := svc.SendTicketEmail(context.Background(), 10, tc.messageID)
			require.NoError(t, err)
			require.Len(t, sender.sent, 1)
			input := sender.sent[0]
			require.Equal(t, tc.wantEvent, input.Event)
			require.Equal(t, tc.wantRecipient, input.RecipientEmail)
			require.Equal(t, "10", input.Variables["ticket_id"])
			require.NotEmpty(t, input.Variables["ticket_subject"])
			if tc.wantEvent == ticketpkg.EmailEventTicketAdminNotify {
				require.Equal(t, "customer", input.Variables["requester_name"])
				require.Equal(t, "customer@example.test", input.Variables["requester_email"])
				require.Contains(t, input.Variables["ticket_url"], "/admin/tickets/10")
			} else {
				require.Contains(t, input.Variables["ticket_url"], "/tickets/10")
			}
			require.Contains(t, input.RawHTMLVariables["conversation_html"], "need help")
		})
	}
}
