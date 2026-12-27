package admin

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// IntelligenceHandler serves the admin intelligence status endpoints.
type IntelligenceHandler struct {
	svc          *service.IntelligenceService
	frameOrigins []string
}

func NewIntelligenceHandler(svc *service.IntelligenceService, cfg *config.Config) *IntelligenceHandler {
	return &IntelligenceHandler{svc: svc, frameOrigins: intelligenceFrameOrigins(cfg)}
}

func intelligenceFrameOrigins(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	seen := map[string]bool{}
	origins := make([]string, 0, 1+len(cfg.CORS.AllowedOrigins))
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "*" || !strings.Contains(raw, "://") {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return
		}
		origin := scheme + "://" + strings.ToLower(u.Host)
		if seen[origin] {
			return
		}
		seen[origin] = true
		origins = append(origins, origin)
	}
	add(cfg.Server.FrontendURL)
	for _, origin := range cfg.CORS.AllowedOrigins {
		add(origin)
	}
	return origins
}

type intelligenceRunRequest struct {
	Kind string `json:"kind"`
}

type intelligenceSettingsRequest struct {
	AuditBaseURL string `json:"audit_base_url"`
}

func isAdminIntelligenceRequest(c *gin.Context) bool {
	role, ok := middleware.GetUserRoleFromContext(c)
	return ok && role == service.RoleAdmin
}

func currentIntelligenceUserID(c *gin.Context) int64 {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		return 0
	}
	return subject.UserID
}

// Status GET /intelligence/status
func (h *IntelligenceHandler) Status(c *gin.Context) {
	var (
		status *service.IntelligenceStatusResponse
		err    error
	)
	if isAdminIntelligenceRequest(c) {
		status, err = h.svc.GetStatus(c.Request.Context())
	} else {
		status, err = h.svc.GetStatusForUser(c.Request.Context(), currentIntelligenceUserID(c))
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// Settings GET /admin/intelligence/settings
func (h *IntelligenceHandler) Settings(c *gin.Context) {
	response.Success(c, h.svc.GetSettings(c.Request.Context()))
}

// UpdateSettings PUT /admin/intelligence/settings
func (h *IntelligenceHandler) UpdateSettings(c *gin.Context) {
	var req intelligenceSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	settings, err := h.svc.UpdateSettings(c.Request.Context(), req.AuditBaseURL)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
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
	detectionID, _ := strconv.ParseInt(c.Query("detection_id"), 10, 64)
	var (
		runs   []service.IntelligenceProbeRunDetail
		runErr error
	)
	switch {
	case detectionID > 0 && isAdminIntelligenceRequest(c):
		runs, runErr = h.svc.ListRunsByDetection(c.Request.Context(), detectionID, limit)
	case detectionID > 0:
		runs, runErr = h.svc.ListRunsByDetectionForUser(c.Request.Context(), currentIntelligenceUserID(c), detectionID, limit)
	case isAdminIntelligenceRequest(c):
		runs, runErr = h.svc.ListTargetRuns(c.Request.Context(), targetID, c.Query("kind"), limit)
	default:
		runs, runErr = h.svc.ListTargetRunsForUser(c.Request.Context(), currentIntelligenceUserID(c), targetID, c.Query("kind"), limit)
	}
	if runErr != nil {
		response.ErrorFrom(c, runErr)
		return
	}
	response.Success(c, gin.H{"items": runs})
}

// Detections GET /intelligence/detections?target_id=1&limit=20
// Returns detection headers (answered X/N etc.); user requests are scoped to
// visible groups and stripped of the model name.
func (h *IntelligenceHandler) Detections(c *gin.Context) {
	targetID, err := strconv.ParseInt(c.Query("target_id"), 10, 64)
	if err != nil || targetID <= 0 {
		response.BadRequest(c, "invalid target id")
		return
	}
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
			limit = parsed
		}
	}
	var (
		detections []service.IntelligenceDetection
		listErr    error
	)
	if isAdminIntelligenceRequest(c) {
		detections, listErr = h.svc.ListTargetDetections(c.Request.Context(), targetID, limit)
	} else {
		detections, listErr = h.svc.ListTargetDetectionsForUser(c.Request.Context(), currentIntelligenceUserID(c), targetID, limit)
	}
	if listErr != nil {
		response.ErrorFrom(c, listErr)
		return
	}
	response.Success(c, gin.H{"items": detections})
}

// Artifact GET /admin/intelligence/artifacts/:id
func (h *IntelligenceHandler) Artifact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid artifact id")
		return
	}
	var (
		artifact    *service.IntelligenceProbeArtifact
		artifactErr error
	)
	if isAdminIntelligenceRequest(c) {
		artifact, artifactErr = h.svc.GetArtifact(c.Request.Context(), id)
	} else {
		artifact, artifactErr = h.svc.GetArtifactForUser(c.Request.Context(), currentIntelligenceUserID(c), id)
	}
	if artifactErr != nil {
		response.ErrorFrom(c, artifactErr)
		return
	}
	response.Success(c, artifact)
}

// RenderArtifact GET /intelligence/artifacts/:id/render?token=...
// Serves the sandbox-wrapped model HTML on the same origin with its own strict
// CSP so the iframe can execute inline animation scripts without inheriting
// the admin SPA's script restrictions.
func (h *IntelligenceHandler) RenderArtifact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid artifact id")
		return
	}
	artifact, err := h.svc.ResolveArtifactRender(c.Request.Context(), id, c.Query("token"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	origins := append([]string(nil), h.frameOrigins...)
	if h.svc != nil {
		if siteURL := h.svc.SiteURL(c.Request.Context()); siteURL != "" {
			runtimeOrigins := intelligenceFrameOrigins(&config.Config{Server: config.ServerConfig{FrontendURL: siteURL}})
			seen := map[string]bool{}
			for _, origin := range origins {
				seen[origin] = true
			}
			for _, origin := range runtimeOrigins {
				if !seen[origin] {
					seen[origin] = true
					origins = append(origins, origin)
				}
			}
		}
	}
	frameAncestors := "'self'"
	if len(origins) > 0 {
		frameAncestors += " " + strings.Join(origins, " ")
	}
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors "+frameAncestors+"; sandbox allow-scripts")
	if len(origins) > 0 {
		// CSP frame-ancestors controls the allowed parent origins; the legacy
		// X-Frame-Options header cannot express a cross-origin allowlist.
		c.Writer.Header().Del("X-Frame-Options")
	} else {
		c.Header("X-Frame-Options", "SAMEORIGIN")
	}
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(artifact.HTML))
}
