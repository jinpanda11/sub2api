package ticket

import (
	"context"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type sharedSettingNotFoundStub struct{}

func (sharedSettingNotFoundStub) GetValue(context.Context, string) (string, error) {
	// Mirrors service.ErrSettingNotFound returned by the target setting repository.
	return "", infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
}

func TestTicketAdminRecipientAcceptsSharedSettingNotFoundError(t *testing.T) {
	repo := &ticketRepoStub{ticket: Ticket{ID: 10, UserID: 7, Status: "open"}}
	sender := &stubEmailSender{settings: sharedSettingNotFoundStub{}}
	svc := NewTicketService(repo, &ticketUsersStub{
		user:  &UserAccount{ID: 7, Active: true, Email: "customer@example.test"},
		admin: &UserAccount{ID: 1, Active: true, Admin: true, Email: "boss@example.test"},
	})
	svc.SetEmailSender(sender)
	err := svc.SendAdminNotifyEmail(context.Background(), &TicketDetail{
		Ticket:   &Ticket{ID: 10, UserID: 7, Subject: "Help"},
		Messages: []TicketMessage{{ID: 1, AuthorRole: "user", Kind: "reply", Content: "hi"}},
	}, 1)
	require.NoError(t, err)
	require.Len(t, sender.sent, 1)
	require.Equal(t, "boss@example.test", sender.sent[0].RecipientEmail)
	require.Equal(t, EmailEventTicketAdminNotify, sender.sent[0].Event)
}
