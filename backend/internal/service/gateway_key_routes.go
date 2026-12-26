package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

// Smart-routing candidate iteration.
//
// Every selection entry point (SelectAccountForModelWithExclusions,
// SelectAccountWithLoadAwareness, SelectAccountWithSchedulerForCapability,
// SelectAccountWithSchedulerForImages, SelectAccountForTokenCount) iterates the
// same ordered candidate groups. This file owns that iteration so the entrance
// predicate, the candidate filters and the per-request lookups stay identical:
//
//   - Only apiKey.IsSmartRouting() enables the multi-group path. A stale route
//     list on a key with smart routing switched off must never fan selection out
//     across groups while billing/session state follows one group.
//   - Candidate groups are resolved snapshot-first (SchedulerSnapshotService's
//     lite view, which skips the account-count aggregate) and memoized, so a
//     plan touches each candidate at most once per attempt.
//   - Capability filters are enforced per candidate instead of relying on the
//     group label alone: image-generation groups, /v1/messages dispatch
//     permission and the schedulable platforms actually present in the group.
//   - The model handed to single-group selection follows the candidate group's
//     own channel mapping, matching what the handler applies to the forwarded
//     body after the group is chosen.

// routeCandidateOptions is the per-request context a plan iterator needs.
type routeCandidateOptions struct {
	// requestPlatform is the concrete platform this request targets (resolved
	// target platform or model detection). Empty means "unknown model".
	requestPlatform string
	// requestedModel is the client-visible model used for allow-list checks and
	// route health attribution.
	requestedModel string
	// imageIntent reports that the request can produce generated images.
	imageIntent bool
	// messagesIntent reports that the request is an Anthropic /v1/messages
	// request that may be dispatched to an OpenAI-compatible candidate.
	messagesIntent bool
}

// routeCandidate is one usable candidate group together with the request-scoped
// state a single-group selection needs.
type routeCandidate struct {
	SourceGroupID int64
	Group         *Group
	// BillingKey is the request API key cloned with this candidate as its
	// effective group.
	BillingKey *APIKey
	// RouteCtx carries the candidate group for downstream scheduling/billing.
	RouteCtx context.Context
	// SelectionModel is the model single-group selection should judge. For the
	// entry group it is the requested model (the handler already applied that
	// group's channel mapping); for any other candidate it is the candidate
	// group's channel-mapped model.
	SelectionModel string
}

// routeCandidateResolver memoizes candidate lookups for one selection attempt.
type routeCandidateResolver struct {
	apiKey       *APIKey
	entryGroupID int64
	snapshot     *SchedulerSnapshotService
	repo         GroupRepository
	channel      *ChannelService
	userSubRepo  UserSubscriptionRepository
	// schedulablePlatforms reports which of the requested platforms currently
	// have a schedulable account in the group. It is lazy: it is only consulted
	// for candidates whose group label does not fit the request platform (the
	// mixed-scheduling pair), keeping the common path free of account queries.
	schedulablePlatforms func(ctx context.Context, groupID int64, platforms []string) map[string]struct{}

	groups      map[int64]*Group
	groupErrors map[int64]error
	subs        map[int64]bool
	platforms   map[string]map[string]struct{}
	models      map[string]string
}

func newRouteCandidateResolver(apiKey *APIKey) *routeCandidateResolver {
	r := &routeCandidateResolver{
		apiKey:      apiKey,
		groups:      make(map[int64]*Group),
		groupErrors: make(map[int64]error),
		subs:        make(map[int64]bool),
		platforms:   make(map[string]map[string]struct{}),
		models:      make(map[string]string),
	}
	if apiKey != nil {
		if apiKey.GroupID != nil {
			r.entryGroupID = *apiKey.GroupID
		} else if apiKey.Group != nil {
			r.entryGroupID = apiKey.Group.ID
		}
	}
	return r
}

// newRouteCandidateResolver wires the resolver to the Claude/Gemini gateway.
func (s *GatewayService) newRouteCandidateResolver(apiKey *APIKey) *routeCandidateResolver {
	r := newRouteCandidateResolver(apiKey)
	r.userSubRepo = s.userSubRepo
	r.snapshot = s.schedulerSnapshot
	r.repo = s.groupRepo
	r.channel = s.channelService
	r.schedulablePlatforms = s.routeCandidateSchedulablePlatforms
	return r
}

// newRouteCandidateResolver wires the resolver to the OpenAI-compatible gateway.
func (s *OpenAIGatewayService) newRouteCandidateResolver(apiKey *APIKey) *routeCandidateResolver {
	r := newRouteCandidateResolver(apiKey)
	r.userSubRepo = s.userSubRepo
	r.snapshot = s.schedulerSnapshot
	r.channel = s.channelService
	r.schedulablePlatforms = s.routeCandidateSchedulablePlatforms
	return r
}

// group resolves one candidate group: request key entry group first, then the
// scheduler snapshot's lite view, then the repository as a last resort.
func (r *routeCandidateResolver) group(ctx context.Context, groupID int64) (*Group, error) {
	if groupID <= 0 {
		return nil, ErrGroupNotFound
	}
	if group, ok := r.groups[groupID]; ok {
		return group, r.groupErrors[groupID]
	}
	if r.apiKey != nil && r.apiKey.Group != nil && r.apiKey.Group.ID == groupID {
		r.groups[groupID] = r.apiKey.Group
		return r.apiKey.Group, nil
	}
	var (
		group *Group
		err   error
	)
	if r.snapshot != nil {
		group, err = r.snapshot.GetGroupByIDLite(ctx, groupID)
	}
	if group == nil && r.repo != nil {
		group, err = r.repo.GetByIDLite(ctx, groupID)
	}
	if group == nil && r.channel != nil && r.channel.groupRepo != nil {
		group, err = r.channel.groupRepo.GetByIDLite(ctx, groupID)
	}
	if group == nil && err == nil {
		err = ErrGroupNotFound
	}
	r.groups[groupID] = group
	r.groupErrors[groupID] = err
	return group, err
}

// schedulablePlatformsFor returns the requested platforms that currently have a
// schedulable account in the group, memoized per (group, platform set).
func (r *routeCandidateResolver) schedulablePlatformsFor(ctx context.Context, groupID int64, platforms []string) map[string]struct{} {
	key := fmt.Sprintf("%d|%s", groupID, strings.Join(platforms, ","))
	if present, ok := r.platforms[key]; ok {
		return present
	}
	var present map[string]struct{}
	if r.schedulablePlatforms != nil {
		present = r.schedulablePlatforms(ctx, groupID, platforms)
	}
	r.platforms[key] = present
	return present
}

// usable applies the per-candidate filters shared by every selection entry.
func (r *routeCandidateResolver) usable(ctx context.Context, group *Group, opts routeCandidateOptions) (bool, string) {
	if group == nil {
		return false, "group_unavailable"
	}
	if !group.IsActive() {
		return false, "group_inactive"
	}
	// The allow-list is judged against the client-requested model (the public
	// name the group model allowlist middleware validates for single-group keys),
	// not the channel-mapped upstream model.
	if !groupAllowsRequestedModel(group, opts.requestedModel) {
		return false, "model_not_allowed"
	}
	if opts.imageIntent && !GroupAllowsImageGeneration(group) {
		return false, "image_not_allowed"
	}
	if opts.messagesIntent && !routeGroupAllowsMessagesDispatch(group) {
		return false, "messages_dispatch_forbidden"
	}
	if groupPlatformFitsRequest(group.Platform, opts.requestPlatform) {
		return true, ""
	}
	// The group label does not fit the request platform. The only way such a group
	// can still serve the request is mixed scheduling (a gemini group served by
	// mixed-scheduling antigravity accounts for an anthropic request, and vice
	// versa). Checking it costs an account query, so it is limited to those
	// platform pairs; openai-family groups only ever serve their exact platform.
	if !routeGroupMayMixAcrossPlatforms(group.Platform, opts.requestPlatform) {
		return false, "group_filtered"
	}
	if groupUsableForRequest(group, opts.requestPlatform, opts.requestedModel,
		r.schedulablePlatformsFor(ctx, group.ID, mixedSchedulingServingPlatforms(group.Platform, opts.requestPlatform))) {
		return true, ""
	}
	return false, "group_filtered"
}

// mixedSchedulingServingPlatforms returns the account platforms that could serve
// a request whose platform does not match the group's label. Mixed scheduling
// only folds antigravity accounts into anthropic/gemini groups, so the group's
// own platform plus antigravity are the only candidates worth probing.
func mixedSchedulingServingPlatforms(groupPlatform, requestPlatform string) []string {
	switch {
	case groupPlatform == PlatformGemini && requestPlatform == PlatformAnthropic:
		return []string{PlatformGemini, PlatformAntigravity}
	case groupPlatform == PlatformAnthropic && requestPlatform == PlatformGemini:
		return []string{PlatformAnthropic, PlatformAntigravity}
	default:
		return []string{groupPlatform}
	}
}

// routeGroupMayMixAcrossPlatforms reports whether a group whose platform label
// does not fit the request may still be served by mixed-scheduling accounts of
// another platform. Mixed scheduling only covers antigravity accounts inside
// anthropic/gemini groups, so the cross-family pairs are anthropic <-> gemini.
func routeGroupMayMixAcrossPlatforms(groupPlatform, requestPlatform string) bool {
	switch {
	case groupPlatform == PlatformGemini && requestPlatform == PlatformAnthropic:
		return true
	case groupPlatform == PlatformAnthropic && requestPlatform == PlatformGemini:
		return true
	default:
		return false
	}
}

// selectionModel returns the model single-group selection should judge for this
// candidate. The entry group keeps the caller's model: its channel mapping was
// already applied by the handler before selection.
func (r *routeCandidateResolver) selectionModel(ctx context.Context, group *Group, requestedModel string) string {
	requestedModel = strings.TrimSpace(requestedModel)
	if r.channel == nil || group == nil || requestedModel == "" || group.ID <= 0 {
		return requestedModel
	}
	if r.entryGroupID > 0 && group.ID == r.entryGroupID {
		return requestedModel
	}
	// Composite groups resolve their channel mapping per request target platform
	// after an account is chosen; a composite-scoped lookup here would match rows
	// across platforms, so it is left to the handler.
	if group.Platform == PlatformComposite {
		return requestedModel
	}
	key := fmt.Sprintf("%d|%s", group.ID, requestedModel)
	if model, ok := r.models[key]; ok {
		return model
	}
	model := requestedModel
	if mapping := r.channel.ResolveChannelMapping(ctx, group.ID, requestedModel); mapping.Mapped {
		if mapped := strings.TrimSpace(mapping.MappedModel); mapped != "" {
			model = mapped
		}
	}
	r.models[key] = model
	return model
}

// subscriptionUsable memoizes the subscription precheck per candidate group so
// repeated candidates inside one attempt do not re-read the repository.
func (r *routeCandidateResolver) subscriptionUsable(ctx context.Context, group *Group) bool {
	if group == nil || !group.IsSubscriptionType() {
		return true
	}
	if usable, ok := r.subs[group.ID]; ok {
		return usable
	}
	usable := routeGroupSubscriptionUsable(ctx, r.userSubRepo, r.apiKey, group)
	r.subs[group.ID] = usable
	return usable
}

// prepare resolves and validates one candidate. It reports a skip reason through
// skips and returns false when the candidate cannot be selected.
func (r *routeCandidateResolver) prepare(ctx context.Context, sourceGroupID int64, opts routeCandidateOptions, skips routeSkipCounter) (*routeCandidate, bool) {
	group, err := r.group(ctx, sourceGroupID)
	if err != nil || group == nil {
		skips.add("group_unavailable")
		return nil, false
	}
	if usable, reason := r.usable(ctx, group, opts); !usable {
		skips.add(reason)
		return nil, false
	}
	if !routeGroupAllowedForSmartFailover(ctx, group) {
		skips.add("composite_unsupported")
		return nil, false
	}
	routed := cloneAPIKeyWithGroupID(r.apiKey, group)
	if !apiKeyRouteGroupAllowed(routed) {
		skips.add("unauthorized")
		return nil, false
	}
	if !r.subscriptionUsable(ctx, group) {
		skips.add("subscription_invalid")
		return nil, false
	}
	selectionModel := r.selectionModel(ctx, group, opts.requestedModel)
	routeCtx := ContextWithAPIKeyRoute(ctx, routed)
	if selectionModel != strings.TrimSpace(opts.requestedModel) {
		// Model-scoped account state (for example Bedrock scheduling keys) must
		// follow the model this candidate is judged by, the same one the handler
		// forwards once the group switch is applied.
		routeCtx = WithGatewaySchedulingModel(routeCtx, selectionModel)
	}
	return &routeCandidate{
		SourceGroupID:  sourceGroupID,
		Group:          group,
		BillingKey:     routed,
		RouteCtx:       routeCtx,
		SelectionModel: selectionModel,
	}, true
}

// routeGroupAllowsMessagesDispatch mirrors the handler's
// allowOpenAICompatibleMessagesDispatch for one candidate group: grok and
// multi-protocol API-key providers serve /v1/messages natively, groups outside
// the OpenAI gateway family do not use the switch at all, and composite
// candidates resolve their target later (the handler re-checks the switch after
// selection). Only OpenAI-family candidates are bound by AllowMessagesDispatch.
func routeGroupAllowsMessagesDispatch(group *Group) bool {
	if group == nil {
		return true
	}
	switch {
	case group.Platform == PlatformGrok:
		return true
	case IsMultiProtocolAPIKeyProvider(group.Platform):
		return true
	case !domain.UsesOpenAIGateway(group.Platform):
		// anthropic / gemini / antigravity / composite: the switch is sanitized
		// off for these platforms and must not filter them.
		return true
	default:
		return group.AllowMessagesDispatch
	}
}

// routeCandidateIterator walks a route plan's ordered candidates. Failures are
// request-scoped: they only release the half-open probe this request claimed and
// mark the group failed for this request, never cooling group health.
type routeCandidateIterator struct {
	ctx      context.Context
	apiKey   *APIKey
	model    string
	session  string
	opts     routeCandidateOptions
	resolver *routeCandidateResolver
	plan     routeGroupPlan
	order    []int64
	index    int
	skips    routeSkipCounter
	lastErr  error
}

func newRouteCandidateIterator(ctx context.Context, apiKey *APIKey, model, session string, opts routeCandidateOptions, resolver *routeCandidateResolver, plan routeGroupPlan) *routeCandidateIterator {
	return &routeCandidateIterator{
		ctx:      ctx,
		apiKey:   apiKey,
		model:    model,
		session:  session,
		opts:     opts,
		resolver: resolver,
		plan:     plan,
		order:    plan.Order,
		skips:    routeSkipCounter{},
	}
}

// Next returns the next selectable candidate, or nil when the plan is exhausted.
func (it *routeCandidateIterator) Next() *routeCandidate {
	for it.index < len(it.order) {
		sourceGroupID := it.order[it.index]
		it.index++
		candidate, ok := it.resolver.prepare(it.ctx, sourceGroupID, it.opts, it.skips)
		if !ok {
			continue
		}
		return candidate
	}
	return nil
}

// Settle records the candidate that served the request.
func (it *routeCandidateIterator) Settle(candidate *routeCandidate) {
	it.plan.releaseUnusedProbes(candidate.SourceGroupID)
	setActiveRoute(it.ctx, it.apiKey.ID, it.model, it.session, candidate.SourceGroupID, candidate.Group.ID, it.plan.health, it.plan.probeGenFor(candidate.SourceGroupID))
	it.plan.remember(it.ctx, candidate.SourceGroupID)
	applyRouteGroupToAPIKey(it.apiKey, candidate.Group)
}

// Fail records a selection failure for candidate. Returning false means the
// request must stop with this error instead of trying another candidate.
func (it *routeCandidateIterator) Fail(candidate *routeCandidate, err error) bool {
	recordRouteSelectionHealth(it.plan, candidate.SourceGroupID, it.model, err)
	it.lastErr = err
	markRouteGroupFailed(it.ctx, candidate.SourceGroupID)
	if !shouldContinueAlongKeyRoutes(err) {
		it.plan.releaseUnusedProbes(0)
		return false
	}
	return true
}

// Finish builds the terminal error once the plan is exhausted.
func (it *routeCandidateIterator) Finish() error {
	it.plan.releaseUnusedProbes(0)
	if it.lastErr != nil {
		if summary := it.skips.summary(); summary != "" && errors.Is(it.lastErr, ErrNoAvailableAccounts) {
			return fmt.Errorf("%w (%s)", it.lastErr, summary)
		}
		return it.lastErr
	}
	if summary := it.skips.summary(); summary != "" {
		return fmt.Errorf("%w: model %s not available in any route group (%s)", ErrNoAvailableAccounts, it.model, summary)
	}
	return fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, it.model)
}

// routeCandidateOptionsFromContext derives the shared filter options from the
// request context and the caller-provided platform.
func routeCandidateOptionsFromContext(ctx context.Context, requestPlatform, requestedModel string) routeCandidateOptions {
	return routeCandidateOptions{
		requestPlatform: requestPlatform,
		requestedModel:  requestedModel,
		imageIntent:     OpenAIImageGenerationIntentFromContext(ctx),
		messagesIntent:  OpenAIMessagesDispatchIntentFromContext(ctx),
	}
}

// routeCandidateSchedulablePlatforms reports which of `platforms` have a
// schedulable account in the group, using the scheduler snapshot first and the
// database only when the snapshot cannot answer (Claude/Gemini gateway).
func (s *GatewayService) routeCandidateSchedulablePlatforms(ctx context.Context, groupID int64, platforms []string) map[string]struct{} {
	present := make(map[string]struct{}, len(platforms))
	if s == nil || len(platforms) == 0 {
		return present
	}
	for _, platform := range platforms {
		platform = strings.TrimSpace(platform)
		if platform == "" {
			continue
		}
		accounts, err := s.listSchedulableAccountsSinglePlatform(ctx, &groupID, platform, false)
		if err != nil {
			continue
		}
		if len(accounts) > 0 {
			present[platform] = struct{}{}
		}
	}
	return present
}

// routeCandidateSchedulablePlatforms reports which of `platforms` have a
// schedulable account in the group (OpenAI-compatible gateway). The OpenAI
// scheduler also consults the snapshot first and falls back to the repository.
func (s *OpenAIGatewayService) routeCandidateSchedulablePlatforms(ctx context.Context, groupID int64, platforms []string) map[string]struct{} {
	present := make(map[string]struct{}, len(platforms))
	if s == nil || groupID <= 0 || len(platforms) == 0 {
		return present
	}
	seen := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platform = strings.TrimSpace(platform)
		if platform == "" {
			continue
		}
		if _, ok := seen[platform]; ok {
			continue
		}
		seen[platform] = struct{}{}
		var accounts []Account
		var err error
		if s.schedulerSnapshot != nil {
			accounts, _, err = s.schedulerSnapshot.ListSchedulableAccounts(ctx, &groupID, platform, true)
		}
		if err != nil || (s.schedulerSnapshot == nil && s.accountRepo != nil) {
			if s.accountRepo == nil {
				continue
			}
			accounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
			if err != nil {
				continue
			}
		}
		if len(accounts) > 0 {
			present[platform] = struct{}{}
		}
	}
	return present
}

type openAIMessagesDispatchIntentContextKey struct{}

// WithOpenAIMessagesDispatchIntent marks a request as an Anthropic /v1/messages
// call that may be dispatched to an OpenAI-compatible candidate. Candidate
// selection then enforces each group's AllowMessagesDispatch switch instead of
// failing after a group has already been chosen.
func WithOpenAIMessagesDispatchIntent(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIMessagesDispatchIntentContextKey{}, true)
}

// OpenAIMessagesDispatchIntentFromContext reports whether the request is an
// Anthropic /v1/messages call.
func OpenAIMessagesDispatchIntentFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, ok := ctx.Value(openAIMessagesDispatchIntentContextKey{}).(bool)
	return ok && enabled
}
