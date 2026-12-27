package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func registerIntelligenceRoutes(admin *gin.RouterGroup, h *handler.Handlers, stepUpAuth middleware.StepUpAuthMiddleware) {
	intelligence := admin.Group("/intelligence")
	{
		intelligence.GET("/status", h.Admin.Intelligence.Status)
		intelligence.GET("/settings", h.Admin.Intelligence.Settings)
		intelligence.PUT("/settings", gin.HandlerFunc(stepUpAuth), h.Admin.Intelligence.UpdateSettings)
		intelligence.POST("/targets", h.Admin.Intelligence.CreateTarget)
		intelligence.PUT("/targets/:id", h.Admin.Intelligence.UpdateTarget)
		intelligence.DELETE("/targets/:id", h.Admin.Intelligence.DeleteTarget)
		intelligence.POST("/targets/:id/run", h.Admin.Intelligence.RunTarget)
		intelligence.GET("/artifacts/:id", h.Admin.Intelligence.Artifact)
		intelligence.GET("/runs", h.Admin.Intelligence.Runs)
		intelligence.GET("/detections", h.Admin.Intelligence.Detections)
	}
}

// RegisterIntelligencePublicRoutes registers the token-protected same-origin
// animation render endpoint. It is intentionally outside JWT middleware because
// it is loaded as an iframe src with a short-lived signed URL.
func RegisterIntelligencePublicRoutes(v1 *gin.RouterGroup, h *handler.Handlers) {
	if h == nil || h.Admin == nil || h.Admin.Intelligence == nil {
		return
	}
	v1.GET("/intelligence/artifacts/:id/render", h.Admin.Intelligence.RenderArtifact)
}

// registerIntelligenceUserRoutes exposes the read-only intelligence views to
// every authenticated user. Mutations stay under /admin/intelligence.
func registerIntelligenceUserRoutes(authenticated *gin.RouterGroup, h *handler.Handlers, panelRateLimiter *middleware.PanelRateLimiter) {
	if h == nil || h.Admin == nil || h.Admin.Intelligence == nil {
		return
	}
	intelligence := authenticated.Group("/intelligence")
	intelligence.Use(panelRateLimiter.Heavy())
	{
		intelligence.GET("/status", h.Admin.Intelligence.Status)
		intelligence.GET("/artifacts/:id", h.Admin.Intelligence.Artifact)
		intelligence.GET("/runs", h.Admin.Intelligence.Runs)
		intelligence.GET("/detections", h.Admin.Intelligence.Detections)
	}
}
