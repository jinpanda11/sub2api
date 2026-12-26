package adminaccess

import "testing"

func TestScopedPermissionCatalogRequiresExplicitGrant(t *testing.T) {
	for _, id := range []string{"accounts.identity.read", "accounts.usage.read", "accounts.options.write", "accounts.rate.write", "groups.list.read", "groups.capacity.read", "openai.tokens.refresh"} {
		found := false
		for _, entry := range PermissionCatalog() {
			if entry.ID == id {
				found = true
			}
		}
		if !found {
			t.Errorf("权限未登记: %s", id)
		}
	}
	if RouteAllowed(Policy{}, "POST", "/api/v1/admin/openai/refresh-token") {
		t.Fatal("旧策略不得继承新增权限")
	}
}

func TestIntelligencePermissionsRequireExplicitGrant(t *testing.T) {
	readPolicy := Policy{GlobalPermissions: []string{"intelligence.read"}}
	for _, route := range []string{"GET /api/v1/admin/intelligence/status", "GET /api/v1/admin/intelligence/settings", "GET /api/v1/admin/intelligence/runs", "GET /api/v1/admin/intelligence/artifacts/:id"} {
		var method, path string
		for i, c := range route {
			if c == ' ' {
				method, path = route[:i], route[i+1:]
				break
			}
		}
		if !RouteAllowed(readPolicy, method, path) {
			t.Errorf("intelligence.read 无法进入 %s", route)
		}
		if RouteAllowed(Policy{}, method, path) {
			t.Errorf("未授权策略不得进入 %s", route)
		}
	}
	writePolicy := Policy{GlobalPermissions: []string{"intelligence.targets.write"}}
	for _, route := range []string{"POST /api/v1/admin/intelligence/targets", "PUT /api/v1/admin/intelligence/targets/:id", "DELETE /api/v1/admin/intelligence/targets/:id"} {
		var method, path string
		for i, c := range route {
			if c == ' ' {
				method, path = route[:i], route[i+1:]
				break
			}
		}
		if !RouteAllowed(writePolicy, method, path) {
			t.Errorf("intelligence.targets.write 无法进入 %s", route)
		}
		if RouteAllowed(readPolicy, method, path) {
			t.Errorf("intelligence.read 不得进入写接口 %s", route)
		}
	}
	if RouteAllowed(readPolicy, "PUT", "/api/v1/admin/intelligence/settings") {
		t.Fatal("intelligence.read 不得修改审计设置")
	}
	if RouteAllowed(writePolicy, "PUT", "/api/v1/admin/intelligence/settings") {
		t.Fatal("intelligence.targets.write 不得修改审计设置")
	}
	if RouteAllowed(Policy{GlobalPermissions: []string{"intelligence.settings.write"}}, "PUT", "/api/v1/admin/intelligence/settings") {
		t.Fatal("审计回调设置不允许通过受限密钥权限修改")
	}
	runPolicy := Policy{GlobalPermissions: []string{"intelligence.run"}}
	if !RouteAllowed(runPolicy, "POST", "/api/v1/admin/intelligence/targets/:id/run") {
		t.Fatal("intelligence.run 无法进入手动触发接口")
	}
	if RouteAllowed(writePolicy, "POST", "/api/v1/admin/intelligence/targets/:id/run") {
		t.Fatal("intelligence.targets.write 不得进入手动触发接口")
	}
}
