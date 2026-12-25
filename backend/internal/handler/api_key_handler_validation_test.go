//go:build unit

package handler

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateAPIKeyCreateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(1)
	positiveDays, zeroDays, negativeDays := 1, 0, -1
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{Quota: &zero, RateLimit5h: &large, ExpiresInDays: &positiveDays}))

	for _, req := range []CreateAPIKeyRequest{
		{Quota: &negative},
		{Quota: &nan},
		{RateLimit5h: &inf},
		{RateLimit1d: &negative},
		{RateLimit7d: &negative},
		{ExpiresInDays: &zeroDays},
		{ExpiresInDays: &negativeDays},
	} {
		require.Error(t, validateAPIKeyCreateRequest(req))
	}
}

func TestValidateAPIKeyUpdateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(-1)
	require.NoError(t, validateAPIKeyUpdateRequest(UpdateAPIKeyRequest{Quota: &zero, RateLimit7d: &large}))

	for _, req := range []UpdateAPIKeyRequest{
		{Quota: &negative},
		{RateLimit5h: &nan},
		{RateLimit1d: &inf},
		{RateLimit7d: &negative},
	} {
		require.Error(t, validateAPIKeyUpdateRequest(req))
	}
}

// route_group_ids 与 group_ids 同时出现时必须一致，否则 400。
// 别名冲突在 service 层统一判定（返回 SMART_ROUTING_ROUTE_INPUT_CONFLICT），
// handler 校验只覆盖数值限制，避免同一规则两处维护。
func TestValidateAPIKeyRouteAliasConflict(t *testing.T) {
	a, b := []int64{1, 2}, []int64{2, 1}

	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{RouteGroupIDs: a, GroupIDs: a}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{RouteGroupIDs: a}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{GroupIDs: a}))

	require.NoError(t, validateAPIKeyUpdateRequest(UpdateAPIKeyRequest{RouteGroupIDs: &a, GroupIDs: &b}))
	empty := []int64{}
	require.NoError(t, validateAPIKeyUpdateRequest(UpdateAPIKeyRequest{RouteGroupIDs: &empty}))
}
