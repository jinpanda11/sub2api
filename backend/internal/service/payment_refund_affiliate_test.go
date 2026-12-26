//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/stretchr/testify/require"
)

type paymentRefundAffiliateStub struct {
	AffiliateRepository
	calls int
	res   *AffiliateClawbackResult
	err   error
}

func (s *paymentRefundAffiliateStub) ClawbackForOrder(context.Context, int64, float64, float64) (*AffiliateClawbackResult, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	if s.res != nil {
		cp := *s.res
		return &cp, nil
	}
	return &AffiliateClawbackResult{}, nil
}

func TestPaymentService_ApplyAffiliateClawbackForRefund_RecordsAudit(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	stub := &paymentRefundAffiliateStub{res: &AffiliateClawbackResult{Level1: 10, Level2: 2.5, Total: 12.5}}
	svc := &PaymentService{
		entClient:        client,
		affiliateService: NewAffiliateService(stub, nil, nil, nil),
	}
	order := &dbent.PaymentOrder{ID: 4242, Amount: 100}

	svc.applyAffiliateClawbackForRefund(ctx, order, 50)
	require.Equal(t, 1, stub.calls)

	logs, err := client.PaymentAuditLog.Query().
		Where(paymentauditlog.OrderIDEQ("4242"), paymentauditlog.ActionEQ("AFFILIATE_CLAWBACK_APPLIED")).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Contains(t, logs[0].Detail, `"level1Clawback":10`)
	require.Contains(t, logs[0].Detail, `"level2Clawback":2.5`)
}

func TestPaymentService_ApplyAffiliateClawbackForRefund_FailureDoesNotPanicAndAudits(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	stub := &paymentRefundAffiliateStub{err: errors.New("clawback failed")}
	svc := &PaymentService{
		entClient:        client,
		affiliateService: NewAffiliateService(stub, nil, nil, nil),
	}
	order := &dbent.PaymentOrder{ID: 4343, Amount: 100}

	require.NotPanics(t, func() {
		svc.applyAffiliateClawbackForRefund(ctx, order, 100)
	})
	require.Equal(t, 3, stub.calls, "transient clawback failures should be retried")

	logs, err := client.PaymentAuditLog.Query().
		Where(paymentauditlog.OrderIDEQ("4343"), paymentauditlog.ActionEQ("AFFILIATE_CLAWBACK_FAILED")).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, logs, 1)
}
