//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIntelligenceProbeCredentialSkipsBillingGates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(5)
	cfg := &config.Config{}
	makeKey := func(probe bool) *service.APIKey {
		name := "normal-key"
		if probe {
			name = service.IntelligenceProbeKeyNamePrefix + "g5"
		}
		return &service.APIKey{
			ID:      10,
			UserID:  20,
			Name:    name,
			Status:  service.StatusActive,
			GroupID: &groupID,
			Group: &service.Group{
				ID:               groupID,
				Name:             "Subscription group",
				Platform:         service.PlatformAnthropic,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeSubscription,
			},
			User: &service.User{
				ID:       20,
				Email:    "probe-user@example.test",
				Username: "probe-user",
				Role:     service.RoleUser,
				Status:   service.StatusActive,
				Balance:  0,
			},
		}
	}

	cases := []struct {
		name          string
		probe         bool
		rawKey        string
		expiredAt     bool
		expiredStatus bool
		noExpires     bool
		wantStatus    int
	}{
		{
			name:       "internal probe credential bypasses balance and subscription gates",
			probe:      true,
			rawKey:     service.IntelligenceProbeKeyPrefix + "0123456789abcdef",
			wantStatus: http.StatusOK,
		},
		{
			name:       "runtime expired probe credential is blocked",
			probe:      true,
			rawKey:     service.IntelligenceProbeKeyPrefix + "0123456789abcdef",
			expiredAt:  true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:          "expired status probe credential is blocked",
			probe:         true,
			rawKey:        service.IntelligenceProbeKeyPrefix + "0123456789abcdef",
			expiredStatus: true,
			wantStatus:    http.StatusForbidden,
		},
		{
			name:       "legacy probe credential without expires_at is blocked",
			probe:      true,
			rawKey:     service.IntelligenceProbeKeyPrefix + "0123456789abcdef",
			noExpires:  true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "ordinary zero-balance key is still blocked",
			probe:      false,
			rawKey:     "sk-ordinary-key",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "reserved prefix on non-probe key is not enough",
			probe:      false,
			rawKey:     service.IntelligenceProbeKeyPrefix + "0123456789abcdef",
			wantStatus: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key := makeKey(tc.probe)
			key.Key = tc.rawKey
			if tc.probe {
				key.User.Email = service.IntelligenceProbeUserEmail
				key.User.Username = service.IntelligenceProbeUsername
				expires := time.Now().Add(time.Hour)
				key.ExpiresAt = &expires
			}
			if tc.noExpires {
				key.ExpiresAt = nil
			}
			if tc.expiredAt {
				expired := time.Now().Add(-time.Hour)
				key.ExpiresAt = &expired
			}
			if tc.expiredStatus {
				key.Status = service.StatusAPIKeyExpired
			}
			repo := &stubApiKeyRepo{getByKey: func(context.Context, string) (*service.APIKey, error) {
				copyKey := *key
				return &copyKey, nil
			}}
			svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
			r := gin.New()
			r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(svc, nil, cfg)))
			r.POST("/v1/messages", func(c *gin.Context) { c.Status(http.StatusOK) })
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			req.Header.Set("Authorization", "Bearer "+tc.rawKey)
			r.ServeHTTP(w, req)
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
		})
	}
}
