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
	}
}
