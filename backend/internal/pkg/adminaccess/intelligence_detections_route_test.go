package adminaccess

import "testing"

// TestIntelligenceDetectionsRouteRegistered locks that the detection-rounds
// endpoint added with the 50-question detection feature is registered under
// intelligence.read for scoped admin API keys (fail-closed otherwise), next to
// the existing runs route.
func TestIntelligenceDetectionsRouteRegistered(t *testing.T) {
	readPolicy := Policy{GlobalPermissions: []string{"intelligence.read"}}
	for _, route := range []string{
		"GET /api/v1/admin/intelligence/detections",
		"GET /api/v1/admin/intelligence/runs",
	} {
		var method, path string
		for i, c := range route {
			if c == ' ' {
				method, path = route[:i], route[i+1:]
				break
			}
		}
		if !RouteAllowed(readPolicy, method, path) {
			t.Errorf("intelligence.read must allow %s", route)
		}
		if RouteAllowed(Policy{}, method, path) {
			t.Errorf("unscoped policy must not allow %s", route)
		}
		if RouteAllowed(Policy{GlobalPermissions: []string{"intelligence.targets.write"}}, method, path) {
			t.Errorf("write permission must not grant read-only detection listing %s", route)
		}
	}
	// The detections route is read-only: mutations stay out of reach.
	if RouteAllowed(readPolicy, "POST", "/api/v1/admin/intelligence/detections") {
		t.Fatal("intelligence.read must not create detections")
	}
}
