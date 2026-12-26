//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// handlerAPIKeyRepoStub 记录 service 收到的请求，让 handler 层测试只验证字段透传。
type handlerAPIKeyRepoStub struct {
	service.APIKeyRepository

	key         *service.APIKey
	createCalls []*service.APIKey
	updateObjs  []service.APIKey
	updateMasks []service.APIKeyUpdateFields
}

func (s *handlerAPIKeyRepoStub) Create(_ context.Context, key *service.APIKey) error {
	clone := *key
	s.createCalls = append(s.createCalls, &clone)
	key.ID = 100
	return nil
}

func (s *handlerAPIKeyRepoStub) GetByID(context.Context, int64) (*service.APIKey, error) {
	clone := *s.key
	return &clone, nil
}

func (s *handlerAPIKeyRepoStub) Update(_ context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	clone := *key
	s.updateObjs = append(s.updateObjs, clone)
	s.updateMasks = append(s.updateMasks, fields)
	return nil
}

type handlerGroupRepoStub struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (s *handlerGroupRepoStub) GetByID(_ context.Context, id int64) (*service.Group, error) {
	if group, ok := s.groups[id]; ok {
		return group, nil
	}
	return nil, service.ErrGroupNotFound
}

type handlerUserRepoStub struct {
	service.UserRepository
	user *service.User
}

func (s *handlerUserRepoStub) GetByID(context.Context, int64) (*service.User, error) {
	return s.user, nil
}

func newAPIKeyHandlerRouter(repo *handlerAPIKeyRepoStub, groups map[int64]*service.Group) *gin.Engine {
	gin.SetMode(gin.TestMode)

	user := &service.User{ID: 7, Status: service.StatusActive}
	svc := service.NewAPIKeyService(
		repo,
		&handlerUserRepoStub{user: user},
		&handlerGroupRepoStub{groups: groups},
		nil,
		nil,
		nil,
		&config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}},
	)
	h := NewAPIKeyHandler(svc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7, Concurrency: 5})
		c.Next()
	})
	r.POST("/keys", h.Create)
	r.PUT("/keys/:id", h.Update)
	return r
}

func doAPIKeyRequest(t *testing.T, router *gin.Engine, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func smartRoutingGroups() map[int64]*service.Group {
	return map[int64]*service.Group{
		1: {ID: 1, Name: "g1", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		2: {ID: 2, Name: "g2", Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
}

// group_ids 是 route_group_ids 的别名，handler 必须把它透传给 service。
func TestAPIKeyHandler_CreateAcceptsGroupIDsAlias(t *testing.T) {
	repo := &handlerAPIKeyRepoStub{}
	router := newAPIKeyHandlerRouter(repo, smartRoutingGroups())

	status, body := doAPIKeyRequest(t, router, http.MethodPost, "/keys",
		`{"name":"alias","smart_routing_enabled":true,"group_ids":[2,1]}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Len(t, repo.createCalls, 1)
	require.Equal(t, []int64{2, 1}, repo.createCalls[0].RouteGroupIDs)
	require.True(t, repo.createCalls[0].SmartRoutingEnabled)
	require.NotNil(t, repo.createCalls[0].GroupID)
	require.Equal(t, int64(2), *repo.createCalls[0].GroupID)
}

// 两个别名内容不一致时必须 400，而不是静默选一个。
func TestAPIKeyHandler_CreateRejectsConflictingRouteAliases(t *testing.T) {
	repo := &handlerAPIKeyRepoStub{}
	router := newAPIKeyHandlerRouter(repo, smartRoutingGroups())

	status, body := doAPIKeyRequest(t, router, http.MethodPost, "/keys",
		`{"name":"alias","smart_routing_enabled":true,"route_group_ids":[1,2],"group_ids":[2,1]}`)
	require.Equal(t, http.StatusBadRequest, status, body)
	require.Empty(t, repo.createCalls)
}

func TestAPIKeyHandler_UpdateAcceptsGroupIDsAlias(t *testing.T) {
	primary := int64(1)
	repo := &handlerAPIKeyRepoStub{key: &service.APIKey{
		ID: 100, UserID: 7, Key: "sk-handler-alias", Name: "before", Status: service.StatusActive,
		GroupID:             &primary,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
	}}
	router := newAPIKeyHandlerRouter(repo, smartRoutingGroups())

	status, body := doAPIKeyRequest(t, router, http.MethodPut, "/keys/100", `{"group_ids":[2,1]}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Len(t, repo.updateObjs, 1)
	require.Equal(t, []int64{2, 1}, repo.updateObjs[0].RouteGroupIDs)
	require.Equal(t, int64(2), *repo.updateObjs[0].GroupID)
}

// 只传 group_id 更新智能路由 Key 时，handler 把 service 错误透出为稳定错误码。
func TestAPIKeyHandler_UpdateRejectsGroupIDOnlyForSmartRoutingKey(t *testing.T) {
	primary := int64(1)
	repo := &handlerAPIKeyRepoStub{key: &service.APIKey{
		ID: 100, UserID: 7, Key: "sk-handler-smart", Name: "smart", Status: service.StatusActive,
		GroupID:             &primary,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
	}}
	router := newAPIKeyHandlerRouter(repo, smartRoutingGroups())

	status, body := doAPIKeyRequest(t, router, http.MethodPut, "/keys/100", `{"group_id":2}`)
	require.Equal(t, http.StatusBadRequest, status, body)

	var envelope struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &envelope))
	require.Equal(t, http.StatusBadRequest, envelope.Code)
	require.Equal(t, "API_KEY_SMART_ROUTES_REQUIRE_GROUP_IDS", envelope.Reason)
	require.Empty(t, repo.updateObjs)
}

// Update 响应必须带最终 primary group，避免前端回执显示旧分组。
func TestAPIKeyHandler_UpdateResponseCarriesPrimaryGroup(t *testing.T) {
	primary := int64(1)
	repo := &handlerAPIKeyRepoStub{key: &service.APIKey{
		ID: 100, UserID: 7, Key: "sk-handler-primary", Name: "before", Status: service.StatusActive,
		GroupID:             &primary,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
	}}
	router := newAPIKeyHandlerRouter(repo, smartRoutingGroups())

	status, body := doAPIKeyRequest(t, router, http.MethodPut, "/keys/100",
		`{"smart_routing_enabled":true,"route_group_ids":[2,1]}`)
	require.Equal(t, http.StatusOK, status, body)

	var envelope struct {
		Data struct {
			GroupID     *int64  `json:"group_id"`
			RouteGroups []int64 `json:"route_group_ids"`
			GroupIDs    []int64 `json:"group_ids"`
			RouteMode   string  `json:"route_mode"`
			RouteCount  int     `json:"route_group_count"`
			Smart       bool    `json:"is_smart_routing"`
			Group       *struct {
				ID int64 `json:"id"`
			} `json:"group"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &envelope))
	require.NotNil(t, envelope.Data.GroupID)
	require.Equal(t, int64(2), *envelope.Data.GroupID)
	require.Equal(t, []int64{2, 1}, envelope.Data.RouteGroups)
	require.Equal(t, []int64{2, 1}, envelope.Data.GroupIDs, "group_ids must mirror route_group_ids")
	require.Equal(t, "smart", envelope.Data.RouteMode)
	require.Equal(t, 2, envelope.Data.RouteCount)
	require.True(t, envelope.Data.Smart)
	require.NotNil(t, envelope.Data.Group)
	require.Equal(t, int64(2), envelope.Data.Group.ID)
}
