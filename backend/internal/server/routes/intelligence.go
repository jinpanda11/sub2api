package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/gin-gonic/gin"
)

func registerIntelligenceRoutes(admin *gin.RouterGroup, h *handler.Handlers) {
	intelligence := admin.Group("/intelligence")
	{
		intelligence.GET("/status", h.Admin.Intelligence.Status)
		intelligence.POST("/targets", h.Admin.Intelligence.CreateTarget)
		intelligence.PUT("/targets/:id", h.Admin.Intelligence.UpdateTarget)
		intelligence.DELETE("/targets/:id", h.Admin.Intelligence.DeleteTarget)
		intelligence.POST("/targets/:id/run", h.Admin.Intelligence.RunTarget)
		intelligence.GET("/artifacts/:id", h.Admin.Intelligence.Artifact)
		intelligence.GET("/runs", h.Admin.Intelligence.Runs)
	}
}

// registerIntelligenceUserRoutes exposes the read-only intelligence views to
// every authenticated user. Mutations stay under /admin/intelligence.
func registerIntelligenceUserRoutes(authenticated *gin.RouterGroup, h *handler.Handlers) {
	if h == nil || h.Admin == nil || h.Admin.Intelligence == nil {
		return
	}
	intelligence := authenticated.Group("/intelligence")
	{
		intelligence.GET("/status", h.Admin.Intelligence.Status)
		intelligence.GET("/artifacts/:id", h.Admin.Intelligence.Artifact)
		intelligence.GET("/runs", h.Admin.Intelligence.Runs)
	}
}
