package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsReservedEmail_DingTalkDomain(t *testing.T) {
	require.True(t, isReservedEmail("dingtalk-123@dingtalk-connect.invalid"))
	require.True(t, isReservedEmail("DINGTALK-456@DINGTALK-CONNECT.INVALID")) // case-insensitive
	require.False(t, isReservedEmail("real@dingtalk.com"))
}

func TestIsReservedIntelligenceProbeIdentity(t *testing.T) {
	require.True(t, isReservedEmail(IntelligenceProbeUserEmail))
	require.True(t, isReservedEmail("INTELLIGENCE-PROBE@SUB2API.INVALID"))
	require.False(t, isReservedEmail("intelligence-probe@sub2api.example"))

	require.True(t, isReservedUsername(IntelligenceProbeUsername))
	require.True(t, isReservedUsername(" __INTELLIGENCE_PROBE__ "))
	require.False(t, isReservedUsername("normal-user"))
	require.Empty(t, sanitizeReservedUsername(IntelligenceProbeUsername))
	require.Equal(t, "kept", sanitizeReservedUsername(" kept "))
}

func TestLegacyOAuthRejectsIntelligenceProbeEmail(t *testing.T) {
	svc := &AuthService{}
	_, _, err := svc.LoginOrRegisterOAuth(context.Background(), IntelligenceProbeUserEmail, "attacker")
	require.ErrorIs(t, err, ErrEmailReserved)
	_, _, err = svc.loginOrRegisterOAuthWithTokenPair(context.Background(), IntelligenceProbeUserEmail, "attacker", "", "", "", "linuxdo")
	require.ErrorIs(t, err, ErrEmailReserved)
}
