//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseAdminTicketScope_MainOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("default scope resolves to main", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets", nil)
		scope, subsiteID, ok := parseAdminTicketScope(c)
		require.True(t, ok)
		require.Equal(t, ticket.TicketScopeMain, scope)
		require.Nil(t, subsiteID)
	})

	t.Run("scope=main allowed", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets?scope=main", nil)
		scope, subsiteID, ok := parseAdminTicketScope(c)
		require.True(t, ok)
		require.Equal(t, ticket.TicketScopeMain, scope)
		require.Nil(t, subsiteID)
	})

	for _, query := range []string{
		"scope=subsite", "scope=all", "scope=bogus", "subsite_id=12", "scope=main&subsite_id=12",
	} {
		t.Run("rejects "+query, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets?"+query, nil)
			_, _, ok := parseAdminTicketScope(c)
			require.False(t, ok)
			require.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}
