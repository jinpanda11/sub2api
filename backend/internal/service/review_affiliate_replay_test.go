//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/stretchr/testify/require"
)

type reviewReplayStub struct {
	AffiliateRepository
	fn           func(orderID int64) (*AffiliateClawbackResult, error)
	calledOrders []int64
	lastRefund   float64
	lastOrder    float64
}

func (s *reviewReplayStub) ClawbackForOrder(_ context.Context, orderID int64, refundAmount, orderAmount float64) (*AffiliateClawbackResult, error) {
	s.calledOrders = append(s.calledOrders, orderID)
	s.lastRefund, s.lastOrder = refundAmount, orderAmount
	if s.fn != nil {
		return s.fn(orderID)
	}
	return &AffiliateClawbackResult{}, nil
}

func createReviewFailedAudit(t *testing.T, svc *PaymentService, orderID int64, detail string, at time.Time) {
	t.Helper()
	_, err := svc.entClient.PaymentAuditLog.Create().
		SetOrderID(fmt.Sprint(orderID)).
		SetAction("AFFILIATE_CLAWBACK_FAILED").
		SetDetail(detail).
		SetOperator("system").
		SetCreatedAt(at).
		Save(context.Background())
	require.NoError(t, err)
}

func newReviewReplayService(t *testing.T, stub *reviewReplayStub) *PaymentService {
	t.Helper()
	client := newPaymentConfigServiceTestClient(t)
	return &PaymentService{
		entClient:        client,
		affiliateService: NewAffiliateService(stub, nil, nil, nil),
	}
}

func TestReviewAffiliateReplayHappyPath(t *testing.T) {
	stub := &reviewReplayStub{fn: func(orderID int64) (*AffiliateClawbackResult, error) {
		return &AffiliateClawbackResult{Level1: 10, Total: 10}, nil
	}}
	svc := newReviewReplayService(t, stub)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)
	createReviewFailedAudit(t, svc, 7001, `{"refundAmount":50,"orderAmount":100,"error":"db down"}`, base)

	result, err := svc.ReplayRefundAffiliateClawback(ctx, 7001)
	require.NoError(t, err)
	require.InDelta(t, 10.0, result.Total, 1e-9)
	require.Equal(t, []int64{7001}, stub.calledOrders)
	require.InDelta(t, 50.0, stub.lastRefund, 1e-9)
	require.InDelta(t, 100.0, stub.lastOrder, 1e-9)

	logs, err := svc.entClient.PaymentAuditLog.Query().
		Where(paymentauditlog.OrderIDEQ("7001"), paymentauditlog.ActionEQ("AFFILIATE_CLAWBACK_REPLAYED")).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Contains(t, logs[0].Detail, `"totalClawback":10`)

	// A second scan must not replay this order again.
	stub.calledOrders = nil
	stub.fn = func(int64) (*AffiliateClawbackResult, error) {
		t.Fatalf("replayed an already handled order")
		return nil, nil
	}
	n, err := svc.ReplayFailedRefundAffiliateClawbacks(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, stub.calledOrders)
}

// TestReviewAffiliateReplayStarvationOfOlderFailures exposes a starvation bug:
// ReplayFailedRefundAffiliateClawbacks only reads the newest limit*4
// AFFILIATE_CLAWBACK_FAILED rows (no cursor / NOT EXISTS pagination). Once more
// than limit*4 newer permanent failures exist, older replayable failures are
// never scanned again.
// EXPECTED TO FAIL until the scan is cursor-paginated or filters unhandled
// orders (and excludes permanently failing ones from the head window).
func TestReviewAffiliateReplayStarvationOfOlderFailures(t *testing.T) {
	stub := &reviewReplayStub{fn: func(orderID int64) (*AffiliateClawbackResult, error) {
		if orderID == 2000 {
			return &AffiliateClawbackResult{Level1: 5, Total: 5}, nil
		}
		return nil, errors.New("still failing")
	}}
	svc := newReviewReplayService(t, stub)
	ctx := context.Background()
	base := time.Now().Add(-2 * time.Hour)
	createReviewFailedAudit(t, svc, 2000, `{"refundAmount":100,"orderAmount":100,"error":"old"}`, base)
	for i := 0; i < 25; i++ {
		createReviewFailedAudit(t, svc, int64(2001+i), `{"refundAmount":100,"orderAmount":100,"error":"new"}`, base.Add(time.Duration(i+1)*time.Second))
	}

	_, err := svc.ReplayFailedRefundAffiliateClawbacks(ctx, 5)
	require.NoError(t, err)
	require.Contains(t, stub.calledOrders, int64(2000),
		"older replayable failure starved behind newer permanently failing entries")
}

// TestReviewAffiliateReplayZeroResultRepeatsForever exposes another replay
// loop: when ClawbackForOrder returns (0, nil) (e.g. legacy accruals or
// nothing left to claw back), ReplayRefundAffiliateClawback writes no
// handled marker while ReplayFailedRefundAffiliateClawbacks counts it as
// replayed, so the same order is retried on every 20s runner cycle forever.
// EXPECTED TO FAIL until a zero-result replay also records a handled marker.
func TestReviewAffiliateReplayZeroResultRepeatsForever(t *testing.T) {
	stub := &reviewReplayStub{fn: func(int64) (*AffiliateClawbackResult, error) {
		return &AffiliateClawbackResult{}, nil
	}}
	svc := newReviewReplayService(t, stub)
	ctx := context.Background()
	createReviewFailedAudit(t, svc, 3000, `{"refundAmount":100,"orderAmount":100,"error":"db down"}`, time.Now().Add(-time.Hour))

	n, err := svc.ReplayFailedRefundAffiliateClawbacks(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, len(stub.calledOrders))

	n, err = svc.ReplayFailedRefundAffiliateClawbacks(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, len(stub.calledOrders), "zero-result replay must be marked handled and not retried every cycle")
}

func TestReviewAffiliateReplayIgnoresLegacyFailureWithoutOrderAmount(t *testing.T) {
	stub := &reviewReplayStub{fn: func(int64) (*AffiliateClawbackResult, error) {
		t.Fatalf("must not replay failure audit without orderAmount")
		return nil, nil
	}}
	svc := newReviewReplayService(t, stub)
	ctx := context.Background()
	createReviewFailedAudit(t, svc, 4000, `{"refundAmount":100,"error":"legacy failure row"}`, time.Now().Add(-time.Hour))

	result, err := svc.ReplayRefundAffiliateClawback(ctx, 4000)
	require.NoError(t, err)
	require.Zero(t, result.Total)
	require.Empty(t, stub.calledOrders)
}
