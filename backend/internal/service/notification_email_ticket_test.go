package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTicketNotificationEventsAreListedWithSupportCategory(t *testing.T) {
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	infos := svc.ListEventInfos()
	events := make(map[string]NotificationEmailEventInfo, len(infos))
	for _, info := range infos {
		events[info.Event] = info
	}
	for _, event := range []string{NotificationEmailEventTicketReply, NotificationEmailEventTicketAdminNotify} {
		info, ok := events[event]
		require.Truef(t, ok, "expected %s to be listed", event)
		require.Equal(t, "support", info.Category)
		require.False(t, info.Optional)
		require.Contains(t, info.Placeholders, "ticket_id")
		require.Contains(t, info.Placeholders, "ticket_subject")
		require.Contains(t, info.Placeholders, "ticket_url")
		require.Contains(t, info.Placeholders, "ticket_link_display")
		require.Contains(t, info.Placeholders, "conversation_html")
	}
	require.Contains(t, events[NotificationEmailEventTicketAdminNotify].Placeholders, "requester_name")
	require.Contains(t, events[NotificationEmailEventTicketAdminNotify].Placeholders, "requester_email")
}

func TestTicketNotificationOfficialTemplatesAndPreview(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	for _, tc := range []struct {
		event          string
		locale         string
		subject        string
		previewSubject string
		contains       string
		previewed      string
	}{
		{NotificationEmailEventTicketReply, "en", "New reply to ticket #{{ticket_id}}", "New reply to ticket #1024", "Your ticket has a new reply", "Could you help me check this API request?"},
		{NotificationEmailEventTicketReply, "zh", "您的工单已有新的回复", "您的工单已有新的回复", "您的工单已有新的回复", "你好，我的 API 请求遇到了问题"},
		{NotificationEmailEventTicketAdminNotify, "en", "Ticket #{{ticket_id}} has a new message", "Ticket #1024 has a new message", "A ticket has a new message", "Could you help me check this API request?"},
		{NotificationEmailEventTicketAdminNotify, "zh", "工单有新消息", "工单有新消息", "工单有新消息", "你好，我的 API 请求遇到了问题"},
	} {
		t.Run(tc.event+"/"+tc.locale, func(t *testing.T) {
			tmpl, err := svc.GetTemplate(ctx, tc.event, tc.locale)
			require.NoError(t, err)
			require.False(t, tmpl.IsCustom)
			require.Contains(t, tmpl.Subject, tc.subject)
			require.Contains(t, tmpl.HTML, "{{conversation_html}}")
			require.Contains(t, tmpl.HTML, "{{ticket_url}}")
			if tc.event == NotificationEmailEventTicketAdminNotify {
				require.Contains(t, tmpl.HTML, "{{requester_name}}")
				require.Contains(t, tmpl.HTML, "{{requester_email}}")
			}
			preview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{Event: tc.event, Locale: tc.locale})
			require.NoError(t, err)
			require.Contains(t, preview.Subject, tc.previewSubject)
			require.Contains(t, preview.HTML, tc.contains)
			require.Contains(t, preview.HTML, tc.previewed)
			require.NotContains(t, preview.HTML, "{{conversation_html}}")
		})
	}
}

func TestTicketNotificationRawHTMLConversationAllowed(t *testing.T) {
	require.True(t, notificationEmailRawHTMLAllowed(NotificationEmailEventTicketReply, "conversation_html"))
	require.True(t, notificationEmailRawHTMLAllowed(NotificationEmailEventTicketAdminNotify, "conversation_html"))
	require.False(t, notificationEmailRawHTMLAllowed(NotificationEmailEventTicketReply, "requester_name"))
	require.False(t, notificationEmailRawHTMLAllowed(NotificationEmailEventTicketAdminNotify, "ticket_subject"))
	require.False(t, notificationEmailRawHTMLAllowed(NotificationEmailEventBalanceLow, "conversation_html"))

	preview, err := renderNotificationEmail(
		NotificationEmailEventTicketReply,
		"Reply #{{ticket_id}}",
		`<div>{{conversation_html}}</div><p>{{recipient_name}}</p>`,
		map[string]string{
			"ticket_id":      "10",
			"recipient_name": `<em>escaped</em>`,
		},
		map[string]string{
			"conversation_html": `<table><tr><td>trusted conversation</td></tr></table>`,
		},
	)
	require.NoError(t, err)
	require.Contains(t, preview.HTML, `<table><tr><td>trusted conversation</td></tr></table>`)
	require.Contains(t, preview.HTML, `&lt;em&gt;escaped&lt;/em&gt;`)
}

func TestTicketNotificationRuntimeVariablesDoNotLeakSamples(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	for _, event := range []string{NotificationEmailEventTicketReply, NotificationEmailEventTicketAdminNotify} {
		t.Run(event, func(t *testing.T) {
			variables := svc.runtimeVariables(ctx, event, "en", NotificationEmailSendInput{
				Variables: map[string]string{
					"ticket_id":      "77",
					"ticket_subject": "Real subject",
				},
			})
			require.Equal(t, "77", variables["ticket_id"])
			require.Equal(t, "Real subject", variables["ticket_subject"])
			require.Empty(t, variables["ticket_url"])
			require.Empty(t, variables["conversation_html"])
			require.Equal(t, "none", variables["ticket_link_display"])
			if event == NotificationEmailEventTicketAdminNotify {
				require.Empty(t, variables["requester_name"])
				require.Empty(t, variables["requester_email"])
			}

			tmpl, err := svc.GetTemplate(ctx, event, "en")
			require.NoError(t, err)
			rendered, err := renderNotificationEmail(event, tmpl.Subject, tmpl.HTML, variables, nil)
			require.NoError(t, err)
			require.NotContains(t, rendered.HTML, "example.com")
			require.NotContains(t, rendered.HTML, "Help with an API request")
			require.NotContains(t, rendered.HTML, "{{")
			require.Contains(t, rendered.HTML, "Real subject")
			require.True(t, strings.Contains(rendered.Subject, "77"))
		})
	}
}
