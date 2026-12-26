package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	ticketpkg "github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

func TestTicketRequesterStatsQueriesUsageLogsAndPaymentOrders(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(ticketRequesterUsageSQL)).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"tokens", "cost"}).AddRow(128000, 3.25))
	mock.ExpectQuery(regexp.QuoteMeta(ticketRequesterRechargeSQL)).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(80.0))
	requester := &ticketpkg.TicketRequester{ID: 7}
	repo.fillRequesterStats(context.Background(), requester)
	require.True(t, requester.UsageStatsAvailable)
	require.Equal(t, int64(128000), requester.TodayTokens)
	require.Equal(t, 3.25, requester.TodayCost)
	require.True(t, requester.RechargeStatsAvailable)
	require.Equal(t, 80.0, requester.Recharged14d)
}

func TestTicketRequesterStatsFailuresDoNotAffectDetail(t *testing.T) {
	repo, mock := ticketSQLMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(ticketRequesterUsageSQL)).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("usage unavailable"))
	mock.ExpectQuery(regexp.QuoteMeta(ticketRequesterRechargeSQL)).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("recharge unavailable"))
	requester := &ticketpkg.TicketRequester{ID: 7}
	repo.fillRequesterStats(context.Background(), requester)
	require.False(t, requester.UsageStatsAvailable)
	require.False(t, requester.RechargeStatsAvailable)
	require.Zero(t, requester.TodayTokens)
	require.Zero(t, requester.TodayCost)
	require.Zero(t, requester.Recharged14d)
}
