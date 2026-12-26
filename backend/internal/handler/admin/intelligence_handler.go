package admin

import (
	"errors"
	"io"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// IntelligenceHandler serves the admin intelligence status endpoints.
type IntelligenceHandler struct {
	svc *service.IntelligenceService
}

func NewIntelligenceHandler(svc *service.IntelligenceService) *IntelligenceHandler {
	return &IntelligenceHandler{svc: svc}
}

type intelligenceRunRequest struct {
	Kind string `json:"kind"`
}

// Status GET /admin/intelligence/status
func (h *IntelligenceHandler) Status(c *gin.Context) {
	status, err := h.svc.GetStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// CreateTarget POST /admin/intelligence/targets
func (h *IntelligenceHandler) CreateTarget(c *gin.Context) {
	var in service.IntelligenceProbeTargetInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	target, err := h.svc.CreateTarget(c.Request.Context(), in)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Created(c, target)
}

// UpdateTarget PUT /admin/intelligence/targets/:id
func (h *IntelligenceHandler) UpdateTarget(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid target id")
		return
	}
	var in service.IntelligenceProbeTargetInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	target, err := h.svc.UpdateTarget(c.Request.Context(), id, in)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, target)
}

// DeleteTarget DELETE /admin/intelligence/targets/:id
func (h *IntelligenceHandler) DeleteTarget(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid target id")
		return
	}
	if err := h.svc.DeleteTarget(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// RunTarget POST /admin/intelligence/targets/:id/run
func (h *IntelligenceHandler) RunTarget(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid target id")
		return
	}
	var req intelligenceRunRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.BadRequest(c, "invalid request body")
		return
	}
	if err := h.svc.ResetTargetSchedule(c.Request.Context(), id, req.Kind); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"queued": true})
}

// Runs GET /intelligence/runs?target_id=1&kind=reasoning&limit=50
func (h *IntelligenceHandler) Runs(c *gin.Context) {
	targetID, err := strconv.ParseInt(c.Query("target_id"), 10, 64)
	if err != nil || targetID <= 0 {
		response.BadRequest(c, "invalid target id")
		return
	}
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
			limit = parsed
		}
	}
	runs, err := h.svc.ListTargetRuns(c.Request.Context(), targetID, c.Query("kind"), limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": runs})
}

// Artifact GET /admin/intelligence/artifacts/:id
func (h *IntelligenceHandler) Artifact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid artifact id")
		return
	}
	artifact, err := h.svc.GetArtifact(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, artifact)
}
