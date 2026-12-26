package handler

import (
	"context"
	"sync"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// inflightReservationEstimator 估算单请求在途预留金额（USD）；false 表示无法定价。
type inflightReservationEstimator interface {
	EstimateInflightReservation(ctx context.Context, apiKey *service.APIKey, req service.InflightEstimateRequest) (float64, bool)
}

// requestMaxOutputTokens 从请求体中提取输出 token 上限（兼容 Anthropic / OpenAI Chat / Responses / Gemini），
// 单遍零拷贝遍历顶层键，保持 max_tokens → max_completion_tokens → max_output_tokens → generationConfig.maxOutputTokens → generation_config.max_output_tokens 优先级。
func requestMaxOutputTokens(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	const (
		maxTokensBit uint8 = 1 << iota
		maxCompletionTokensBit
		maxOutputTokensBit
		genConfigCamelBit
		genConfigSnakeBit
		allMaxTokenBits = maxTokensBit | maxCompletionTokensBit | maxOutputTokensBit | genConfigCamelBit | genConfigSnakeBit
	)
	var seen uint8
	var vals [5]int
	root := gjson.Parse(unsafe.String(unsafe.SliceData(body), len(body)))
	if !root.IsObject() {
		return 0
	}
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "max_tokens":
			if seen&maxTokensBit == 0 {
				seen |= maxTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[0] = int(value.Int())
					return false
				}
			}
		case "max_completion_tokens":
			if seen&maxCompletionTokensBit == 0 {
				seen |= maxCompletionTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[1] = int(value.Int())
				}
			}
		case "max_output_tokens":
			if seen&maxOutputTokensBit == 0 {
				seen |= maxOutputTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[2] = int(value.Int())
				}
			}
		case "generationConfig":
			if seen&genConfigCamelBit == 0 {
				if v := value.Get("maxOutputTokens"); v.Exists() {
					seen |= genConfigCamelBit
					if v.Type == gjson.Number && v.Int() > 0 {
						vals[3] = int(v.Int())
					}
				}
			}
		case "generation_config":
			if seen&genConfigSnakeBit == 0 {
				if v := value.Get("max_output_tokens"); v.Exists() {
					seen |= genConfigSnakeBit
					if v.Type == gjson.Number && v.Int() > 0 {
						vals[4] = int(v.Int())
					}
				}
			}
		}
		return seen != allMaxTokenBits
	})
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// tokenInflightEstimate 文本类请求的估算输入。
func tokenInflightEstimate(model string, body []byte) service.InflightEstimateRequest {
	return service.InflightEstimateRequest{
		Model:     model,
		BodyBytes: len(body),
		MaxTokens: requestMaxOutputTokens(body),
		Kind:      service.InflightEstimateToken,
	}
}

// videoReadInflightEstimate 为服务端多轮 video_read 循环估算在途预留输入（最多 5 轮 + 16 MiB 抽帧预算）。
// 为防止小额 max_output_tokens 绕过多轮在途预留且兼容回退剥离上限的上游，统一按配置的默认输出估算。
func videoReadInflightEstimate(model string, body []byte) service.InflightEstimateRequest {
	var serviceTier, reasoningEffort string
	if len(body) > 0 {
		serviceTier = gjson.GetBytes(body, "service_tier").String()
		if effort := service.CanonicalRequestedReasoningEffort(body, model); effort != nil {
			reasoningEffort = *effort
		}
	}
	return service.InflightEstimateRequest{
		Model:              model,
		BodyBytes:          len(body),
		MaxTokens:          0,
		Kind:               service.InflightEstimateToken,
		Turns:              openaivideo.MaxInferenceTurns,
		ExtraTurnBodyBytes: openaivideo.DefaultMaxTurnFrameBytes,
		ServiceTier:        serviceTier,
		ReasoningEffort:    reasoningEffort,
	}
}

func inflightNoop() {}

// inflightReservationBox keeps the reservation swappable per request. Smart
// routing may select a different group after admission (balance <-> subscription
// or a different rate/price); the deferred release returned by
// reserveInflightBalance must always finish whichever reservation is current.
type inflightReservationBox struct {
	mu       sync.Mutex
	res      *service.InflightReservation
	finished bool
}

func (b *inflightReservationBox) handlerDone() {
	if b == nil {
		return
	}
	b.mu.Lock()
	res := b.res
	b.finished = true
	b.res = nil
	b.mu.Unlock()
	if res != nil {
		res.HandlerDone()
	}
}

func (b *inflightReservationBox) replace(next *service.InflightReservation) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.finished {
		b.mu.Unlock()
		if next != nil {
			next.Release()
		}
		return
	}
	old := b.res
	b.res = next
	b.mu.Unlock()
	if old != nil && old != next {
		// Drop the handler reference immediately so the old group's reservation
		// stops counting against the user before the new one is checked. A
		// billing task that already acquired its own reference keeps it until
		// the deduction completes.
		old.HandlerDone()
	}
}

// current returns the reservation the deferred handlerDone will finish.
func (b *inflightReservationBox) current() *service.InflightReservation {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.res
}

type inflightReservationBoxKey struct{}

func withInflightReservationBox(ctx context.Context, box *inflightReservationBox) context.Context {
	if ctx == nil || box == nil {
		return ctx
	}
	return context.WithValue(ctx, inflightReservationBoxKey{}, box)
}

func inflightReservationBoxFromContext(ctx context.Context) *inflightReservationBox {
	if ctx == nil {
		return nil
	}
	box, _ := ctx.Value(inflightReservationBoxKey{}).(*inflightReservationBox)
	return box
}

// reserveInflightReservation performs the actual estimate/reserve for the
// current apiKey group. Extracted so smart-routing group switches can rerun the
// exact same rules after updating apiKey.Group/subscription.
func reserveInflightReservation(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (*service.InflightReservation, error) {
	if billing == nil || estimator == nil || apiKey == nil || apiKey.User == nil || !billing.InflightReservationEnabled() {
		return nil, nil
	}
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() && subscription != nil {
		return nil, nil
	}
	estimate, priced := estimator.EstimateInflightReservation(ctx, apiKey, req)
	if !priced && billing.InflightReservationFailClosedOnUnpriced() {
		return nil, service.ErrInsufficientBalance
	}
	if estimate <= 0 {
		return nil, nil
	}
	res, err := billing.ReserveInflight(ctx, apiKey.User, apiKey.Group, subscription, estimate)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// reserveInflightBalance 在 CheckBillingEligibility 之后为余额模式请求登记在途预留。
//
// 成功时把预留句柄挂到 c.Request 的 context 上：之后通过 submit*UsageRecordTask 提交的
// 计费任务会接管一个引用，直到余额缓存实际扣减后才释放。返回的 done 必须 defer 调用
// （停止续期并归还 handler 引用；没有提交计费任务时即刻释放）。
// 开关关闭、订阅模式、Redis 故障时返回 no-op（fail-open）；无法定价时默认 fail-open，
// 配置 fail_closed_on_unpriced=true 时返回 ErrInsufficientBalance。
func reserveInflightBalance(
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (func(), error) {
	if c == nil || c.Request == nil {
		return inflightNoop, nil
	}
	ctx := c.Request.Context()
	res, err := reserveInflightReservation(ctx, billing, estimator, apiKey, subscription, req)
	if err != nil {
		return inflightNoop, err
	}
	box := &inflightReservationBox{res: res}
	ctx = withInflightReservationBox(ctx, box)
	ctx = service.WithInflightReservation(ctx, res)
	c.Request = c.Request.WithContext(ctx)
	return box.handlerDone, nil
}

// resyncKeyRouteInflightReservation re-prices the reservation for the group
// smart routing just selected. A supported cache adjusts the existing
// reservation in place (no release window); otherwise the old reservation is
// released and a fresh one created. The same deferred done returned by
// reserveInflightBalance finishes whichever reservation ends up current.
func resyncKeyRouteInflightReservation(
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) error {
	if c == nil || c.Request == nil {
		return nil
	}
	ctx := c.Request.Context()
	box := inflightReservationBoxFromContext(ctx)
	if box == nil {
		return nil
	}
	if apiKey != nil && apiKey.User != nil && billing != nil && billing.InflightReservationEnabled() && estimator != nil {
		estimate, priced := estimator.EstimateInflightReservation(ctx, apiKey, req)
		if !priced && billing.InflightReservationFailClosedOnUnpriced() {
			return service.ErrInsufficientBalance
		}
		next, err := billing.RetargetInflightReservation(ctx, box.current(), apiKey.User, apiKey.Group, subscription, estimate)
		if err != nil {
			return err
		}
		box.replace(next)
		c.Request = c.Request.WithContext(service.WithInflightReservation(ctx, next))
		return nil
	}
	box.replace(nil)
	res, err := reserveInflightReservation(ctx, billing, estimator, apiKey, subscription, req)
	if err != nil {
		return err
	}
	box.replace(res)
	c.Request = c.Request.WithContext(service.WithInflightReservation(ctx, res))
	return nil
}

// reserveInflightBalanceCtx 同 reserveInflightBalance，但返回携带预留句柄的新 context
// （供 WebSocket 等自管 context 的路径）。
func reserveInflightBalanceCtx(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (context.Context, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := reserveInflightReservation(ctx, billing, estimator, apiKey, subscription, req)
	if err != nil {
		return ctx, inflightNoop, err
	}
	box := &inflightReservationBox{res: res}
	ctx = withInflightReservationBox(ctx, box)
	ctx = service.WithInflightReservation(ctx, res)
	return ctx, box.handlerDone, nil
}

// grokMediaInflightEstimate 媒体生成请求的估算输入；状态/内容查询返回空模型（不预留：
// 查询会为已生成的媒体计费，不能因余额预留而拦截用户取回已付费结果）。
func grokMediaInflightEstimate(endpoint service.GrokMediaEndpoint, model string, info service.GrokMediaRequestInfo, body []byte) service.InflightEstimateRequest {
	if !endpoint.IsGenerationRequest() {
		return service.InflightEstimateRequest{}
	}
	switch endpoint {
	case service.GrokMediaEndpointImagesGenerations, service.GrokMediaEndpointImagesEdits:
		return service.InflightEstimateRequest{Model: model, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: info.N}
	default:
		return service.InflightEstimateRequest{
			Model:                model,
			BodyBytes:            len(body),
			Kind:                 service.InflightEstimateVideo,
			Units:                1,
			VideoResolution:      info.Resolution,
			VideoDurationSeconds: info.DurationSeconds,
		}
	}
}

// grokVoiceSTTBytesPerSecond STT 时长粗估（~128kbps 压缩音频）。
const grokVoiceSTTBytesPerSecond = 16000

// grokVoiceInflightEstimate 语音 HTTP 接口估算：TTS 按输入字符数（百万字符），STT 按音频字节粗估时长（小时）。
// 其他接口（custom-voices）无音频计量，返回的估算为 0（不预留）。
func grokVoiceInflightEstimate(endpoint string, body []byte) service.InflightEstimateRequest {
	req := service.InflightEstimateRequest{Model: endpoint, Kind: service.InflightEstimateAudio, AudioMode: endpoint}
	switch endpoint {
	case "tts":
		req.AudioUnits = float64(len([]rune(extractGrokTTSInputText(body)))) / 1e6
	case "stt":
		req.AudioUnits = float64(len(body)) / grokVoiceSTTBytesPerSecond / 3600
	}
	return req
}
