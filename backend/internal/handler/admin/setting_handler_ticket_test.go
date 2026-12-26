package admin

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettingsTicketFieldsPersistAndReturn(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTicketAdminEmail: "",
		service.SettingKeyTicketMinBalance: "20",
		service.SettingKeyTicketDailyLimit: "1",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"ticket_admin_email": " Support@Example.com ",
		"ticket_min_balance": 50.5,
		"ticket_daily_limit": 3,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "Support@Example.com", repo.values[service.SettingKeyTicketAdminEmail])
	require.Equal(t, "50.5", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "3", repo.values[service.SettingKeyTicketDailyLimit])
	require.Contains(t, rec.Body.String(), `"ticket_admin_email":"Support@Example.com"`)
	require.Contains(t, rec.Body.String(), `"ticket_min_balance":50.5`)
	require.Contains(t, rec.Body.String(), `"ticket_daily_limit":3`)

	// Explicit empty email clears it; 0 disables both gates.
	rec = doUpdateSettings(t, h, map[string]any{
		"ticket_admin_email": "",
		"ticket_min_balance": 0,
		"ticket_daily_limit": 0,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "", repo.values[service.SettingKeyTicketAdminEmail])
	require.Equal(t, "0", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "0", repo.values[service.SettingKeyTicketDailyLimit])
}

func TestUpdateSettingsTicketFieldsOmittedKeepsStoredValues(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTicketAdminEmail: "support@example.com",
		service.SettingKeyTicketMinBalance: "35.5",
		service.SettingKeyTicketDailyLimit: "4",
	})
	rec := doUpdateSettings(t, h, map[string]any{"risk_control_enabled": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "support@example.com", repo.values[service.SettingKeyTicketAdminEmail])
	require.Equal(t, "35.5", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "4", repo.values[service.SettingKeyTicketDailyLimit])
	require.Contains(t, rec.Body.String(), `"ticket_min_balance":35.5`)
	require.Contains(t, rec.Body.String(), `"ticket_daily_limit":4`)
}

func TestUpdateSettingsTicketFieldsValidation(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTicketAdminEmail: "support@example.com",
		service.SettingKeyTicketMinBalance: "20",
		service.SettingKeyTicketDailyLimit: "1",
	})

	for _, tc := range []struct {
		name   string
		body   map[string]any
		status int
		expect string
	}{
		{"display name email", map[string]any{"ticket_admin_email": "Support <support@example.com>"}, http.StatusBadRequest, "plain email address"},
		{"invalid email", map[string]any{"ticket_admin_email": "not-an-email"}, http.StatusBadRequest, "plain email address"},
		{"crlf email", map[string]any{"ticket_admin_email": "a@example.com\r\nBcc: x@example.com"}, http.StatusBadRequest, "plain email address"},
		{"min balance negative", map[string]any{"ticket_min_balance": -1}, http.StatusBadRequest, "INVALID_TICKET_MIN_BALANCE"},
		{"min balance too large", map[string]any{"ticket_min_balance": 100000.5}, http.StatusBadRequest, "INVALID_TICKET_MIN_BALANCE"},
		{"min balance null", map[string]any{"ticket_min_balance": nil}, http.StatusBadRequest, "ticket_min_balance must be a valid number"},
		{"daily limit negative", map[string]any{"ticket_daily_limit": -1}, http.StatusBadRequest, "INVALID_TICKET_DAILY_LIMIT"},
		{"daily limit too large", map[string]any{"ticket_daily_limit": 101}, http.StatusBadRequest, "INVALID_TICKET_DAILY_LIMIT"},
		{"daily limit null", map[string]any{"ticket_daily_limit": nil}, http.StatusBadRequest, "ticket_daily_limit must be an integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doUpdateSettings(t, h, tc.body, nil)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tc.expect)
		})
	}
	// No invalid update persisted anything.
	require.Equal(t, "support@example.com", repo.values[service.SettingKeyTicketAdminEmail])
	require.Equal(t, "20", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "1", repo.values[service.SettingKeyTicketDailyLimit])
}

func TestDiffSettingsIncludesTicketFields(t *testing.T) {
	before := &service.SystemSettings{
		TicketAdminEmail: "old@example.com",
		TicketMinBalance: 20,
		TicketDailyLimit: 1,
	}
	after := &service.SystemSettings{
		TicketAdminEmail: "new@example.com",
		TicketMinBalance: 30,
		TicketDailyLimit: 2,
	}
	changed := diffSettings(before, after, &service.AuthSourceDefaultSettings{}, &service.AuthSourceDefaultSettings{}, UpdateSettingsRequest{})
	require.Contains(t, changed, "ticket_admin_email")
	require.Contains(t, changed, "ticket_min_balance")
	require.Contains(t, changed, "ticket_daily_limit")
}

func TestSettingServiceTicketDefaults(t *testing.T) {
	repo := &settingHandlerRepoStub{values: map[string]string{}}
	svc := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	settings, err := svc.GetAllSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "", settings.TicketAdminEmail)
	require.Equal(t, 20.0, settings.TicketMinBalance)
	require.Equal(t, 1, settings.TicketDailyLimit)
}
