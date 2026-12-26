package service

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
)

// --- Ticket ---

type ticketUserRepoAdapter struct {
	repo UserRepository
}

func toTicketUserAccount(u *User) *ticket.UserAccount {
	if u == nil {
		return nil
	}
	return &ticket.UserAccount{
		ID:        u.ID,
		Email:     u.Email,
		Username:  u.Username,
		Balance:   u.Balance,
		Active:    u.IsActive(),
		Admin:     u.IsAdmin(),
		Deleted:   u.DeletedAt != nil,
		SubsiteID: nil,
	}
}

func (a *ticketUserRepoAdapter) GetByID(ctx context.Context, id int64) (*ticket.UserAccount, error) {
	if a == nil || a.repo == nil {
		return nil, nil
	}
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		// Soft-deleted or missing users are reported as absent so TicketService
		// returns the same 401 "active user required" as upstream.
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return toTicketUserAccount(u), nil
}

func (a *ticketUserRepoAdapter) GetFirstAdmin(ctx context.Context) (*ticket.UserAccount, error) {
	if a == nil || a.repo == nil {
		return nil, nil
	}
	u, err := a.repo.GetFirstAdmin(ctx)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return toTicketUserAccount(u), nil
}

type ticketNotificationEmailAdapter struct {
	svc *NotificationEmailService
}

func (a *ticketNotificationEmailAdapter) ResolveRecipientLocale(ctx context.Context, userID int64, addr string) string {
	if a == nil || a.svc == nil {
		return ""
	}
	return a.svc.ResolveRecipientLocale(ctx, userID, addr)
}

func (a *ticketNotificationEmailAdapter) HasSubsiteResolver() bool {
	return false
}

func (a *ticketNotificationEmailAdapter) ResolveSubsiteOriginByUserID(context.Context, int64) (string, bool) {
	return "", false
}

func (a *ticketNotificationEmailAdapter) SettingReader() ticket.SettingReader {
	if a == nil || a.svc == nil || a.svc.settingRepo == nil {
		return nil
	}
	return a.svc.settingRepo
}

func (a *ticketNotificationEmailAdapter) Send(ctx context.Context, input ticket.EmailSendInput) error {
	if a == nil || a.svc == nil {
		return errors.New("notification email service is not configured")
	}
	return a.svc.Send(ctx, NotificationEmailSendInput{
		Event:            input.Event,
		Locale:           input.Locale,
		RecipientEmail:   input.RecipientEmail,
		RecipientName:    input.RecipientName,
		UserID:           input.UserID,
		SourceType:       input.SourceType,
		SourceID:         input.SourceID,
		Variables:        input.Variables,
		RawHTMLVariables: input.RawHTMLVariables,
	})
}

// IsReceiptError: the target NotificationEmailService sends synchronously and
// does not produce delivery receipts, so no error is classified as a receipt error.
func (a *ticketNotificationEmailAdapter) IsReceiptError(error) bool {
	return false
}

func ticketBackgroundJobsDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("SUB2API_DISABLE_BACKGROUND_JOBS")))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// NewTicketService constructs ticket.TicketService with host adapters and runtime hooks.
func NewTicketService(repo ticket.TicketRepository, users UserRepository) *ticket.TicketService {
	var userReader ticket.UserReader
	if users != nil {
		userReader = &ticketUserRepoAdapter{repo: users}
	}
	svc := ticket.NewTicketService(repo, userReader)
	svc.SetRuntimeHooks(ticket.RuntimeHooks{
		BackgroundJobsDisabled: ticketBackgroundJobsDisabled,
	})
	return svc
}

// ProvideTicketService constructs ticket.TicketService with notification email wiring
// and starts the outbox worker on the EmailQueueService lifecycle.
func ProvideTicketService(repo ticket.TicketRepository, users UserRepository, queue *EmailQueueService, notifications *NotificationEmailService) *ticket.TicketService {
	svc := NewTicketService(repo, users)
	if notifications != nil {
		svc.SetEmailSender(&ticketNotificationEmailAdapter{svc: notifications})
		if notifications.settingRepo != nil {
			svc.SetSettingRepository(notifications.settingRepo)
		}
	}
	svc.EnableEmailWake()
	if queue != nil && notifications != nil && !ticketBackgroundJobsDisabled() {
		wg := queue.WaitGroup()
		stopCh := queue.StopChan()
		if wg != nil && stopCh != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				svc.RunEmailWorker(stopCh)
			}()
		}
	}
	return svc
}
