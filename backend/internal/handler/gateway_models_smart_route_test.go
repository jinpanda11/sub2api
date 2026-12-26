package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// smartRouteGroupRepo resolves candidate route groups by id.
type smartRouteGroupRepo struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r *smartRouteGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	if group, ok := r.groups[id]; ok {
		return group, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *smartRouteGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

// newSmartRouteModelsHandler builds a GatewayHandler whose gateway service can
// resolve both the account catalog and the candidate groups of a route key.
func newSmartRouteModelsHandler(repo service.AccountRepository, groups map[int64]*service.Group) *GatewayHandler {
	return &GatewayHandler{
		gatewayService: service.NewGatewayService(
			repo,
			&smartRouteGroupRepo{groups: groups},
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		),
	}
}

func smartRouteKey(primary *service.Group, routeIDs []int64, user *service.User) *service.APIKey {
	primaryID := primary.ID
	return &service.APIKey{
		ID:                  7,
		UserID:              user.ID,
		Status:              service.StatusActive,
		User:                user,
		GroupID:             &primaryID,
		Group:               primary,
		RouteGroupIDs:       routeIDs,
		SmartRoutingEnabled: true,
	}
}

func decodeModelIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var response gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	return modelIDsForTest(response.Data)
}

func TestModelsSmartRoutingUnionsCandidateGroupCatalogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, secondaryID := int64(9100), int64(9101)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	secondary := &service.Group{ID: secondaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	user := &service.User{ID: 9, Status: service.StatusActive}

	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID: {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{
			"model_mapping": map[string]any{"primary-model": "upstream-a", "shared-model": "upstream-shared"},
		}}},
		secondaryID: {{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{
			"model_mapping": map[string]any{"secondary-model": "upstream-b", "shared-model": "upstream-shared"},
		}}},
	}}, map[int64]*service.Group{primaryID: primary, secondaryID: secondary})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, secondaryID}, user))

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	ids := decodeModelIDs(t, rec)
	require.Equal(t, []string{"primary-model", "shared-model", "secondary-model"}, ids,
		"primary group first, then non-entry candidates in route order, stable dedupe")
}

func TestModelsSmartRoutingSkipsUnauthorizedCandidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, secondaryID := int64(9110), int64(9111)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	secondary := &service.Group{ID: secondaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI, IsExclusive: true}
	user := &service.User{ID: 9, Status: service.StatusActive} // not allowed on the exclusive group

	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID:   {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"primary-model": "u"}}}},
		secondaryID: {{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"exclusive-model": "u"}}}},
	}}, map[int64]*service.Group{primaryID: primary, secondaryID: secondary})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, secondaryID}, user))

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"primary-model"}, decodeModelIDs(t, rec), "exclusive candidate group requires AllowedGroups")

	// Once authorized, its catalog is advertised.
	user.AllowedGroups = []int64{secondaryID}
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, secondaryID}, user))
	h.Models(c)
	require.Equal(t, []string{"primary-model", "exclusive-model"}, decodeModelIDs(t, rec))
}

func TestModelsSmartRoutingAppliesCandidateAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, secondaryID := int64(9120), int64(9121)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	secondary := &service.Group{
		ID: secondaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"allowed-*"}},
	}
	user := &service.User{ID: 9, Status: service.StatusActive}

	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID: {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{
			"model_mapping": map[string]any{"primary-model": "u"},
		}}},
		secondaryID: {{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{
			"model_mapping": map[string]any{"allowed-model": "u", "blocked-model": "u"},
		}}},
	}}, map[int64]*service.Group{primaryID: primary, secondaryID: secondary})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, secondaryID}, user))

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"primary-model", "allowed-model"}, decodeModelIDs(t, rec))
}

func TestModelsNonSmartKeyKeepsSingleGroupCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, secondaryID := int64(9130), int64(9131)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	secondary := &service.Group{ID: secondaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	user := &service.User{ID: 9, Status: service.StatusActive}

	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID:   {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"primary-model": "u"}}}},
		secondaryID: {{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"secondary-model": "u"}}}},
	}}, map[int64]*service.Group{primaryID: primary, secondaryID: secondary})

	key := smartRouteKey(primary, []int64{primaryID, secondaryID}, user)
	key.SmartRoutingEnabled = false

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), key)

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"primary-model"}, decodeModelIDs(t, rec),
		"smart routing disabled: only the entry group's catalog")
}

func TestModelsSmartRoutingFallsBackWhenNoCandidateResolves(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, secondaryID := int64(9140), int64(9141)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	user := &service.User{ID: 9, Status: service.StatusActive}

	// Secondary group cannot be resolved by the repository: keep the primary
	// catalog untouched instead of failing the listing.
	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID: {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"primary-model": "u"}}}},
	}}, map[int64]*service.Group{primaryID: primary})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, secondaryID}, user))

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"primary-model"}, decodeModelIDs(t, rec))
}

// The lookup helper itself: smart keys list the union, others report "not
// applicable" so the caller keeps the legacy single-group path.
func TestSmartRouteAdditionalModelsOnlyForSmartKeys(t *testing.T) {
	ctx := context.Background()
	primaryID, secondaryID := int64(9150), int64(9151)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	secondary := &service.Group{ID: secondaryID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	user := &service.User{ID: 9, Status: service.StatusActive}
	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		secondaryID: {{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"secondary-model": "u"}}}},
	}}, map[int64]*service.Group{primaryID: primary, secondaryID: secondary})

	key := smartRouteKey(primary, []int64{primaryID, secondaryID}, user)
	models, ok := h.smartRouteAdditionalModels(ctx, key, service.PlatformOpenAI)
	require.True(t, ok)
	require.Equal(t, []string{"secondary-model"}, models)

	key.SmartRoutingEnabled = false
	models, ok = h.smartRouteAdditionalModels(ctx, key, service.PlatformOpenAI)
	require.False(t, ok)
	require.Empty(t, models)

	models, ok = h.smartRouteAdditionalModels(ctx, nil, service.PlatformOpenAI)
	require.False(t, ok)
	require.Empty(t, models)
}

// Forced platform routes (/antigravity etc.) only advertise candidate groups
// able to serve that platform; the entry group's own listing is unchanged.
func TestModelsSmartRoutingForcedPlatformFiltersCandidates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryID, geminiID, antigravityID := int64(9160), int64(9161), int64(9162)
	primary := &service.Group{ID: primaryID, Status: service.StatusActive, Platform: service.PlatformAnthropic}
	gemini := &service.Group{ID: geminiID, Status: service.StatusActive, Platform: service.PlatformGemini}
	antigravity := &service.Group{ID: antigravityID, Status: service.StatusActive, Platform: service.PlatformAntigravity}
	user := &service.User{ID: 9, Status: service.StatusActive}

	h := newSmartRouteModelsHandler(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		primaryID:     {{ID: 1, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"primary-model": "u"}}}},
		geminiID:      {{ID: 2, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-only": "u"}}}},
		antigravityID: {{ID: 3, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"antigravity-gemini": "u"}}}},
	}}, map[int64]*service.Group{primaryID: primary, geminiID: gemini, antigravityID: antigravity})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/antigravity/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), smartRouteKey(primary, []int64{primaryID, geminiID, antigravityID}, user))
	c.Set(string(middleware2.ContextKeyForcePlatform), service.PlatformAntigravity)

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	ids := decodeModelIDs(t, rec)
	require.Contains(t, ids, "antigravity-gemini")
	require.NotContains(t, ids, "gemini-only", "plain gemini candidates cannot serve a forced antigravity route")
}
