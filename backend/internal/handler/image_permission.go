package handler

import "github.com/Wei-Shaw/sub2api/internal/service"

// imageGenerationPermissionDenied reports whether the request's entry group
// must reject image generation before route selection.
//
// Smart-routing keys defer the check to candidate filtering: their entry group
// can be a subscription/general group (for example Anthropic) while the actual
// image-capable group is another candidate (for example OpenAI).
func imageGenerationPermissionDenied(apiKey *service.APIKey) bool {
	if apiKey == nil {
		return false
	}
	if apiKey.IsSmartRouting() {
		return false
	}
	return !service.GroupAllowsImageGeneration(apiKey.Group)
}
