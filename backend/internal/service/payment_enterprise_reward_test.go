//go:build unit

package service

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseRewardValidation(t *testing.T) {
	now := time.Now()
	valid := EnterpriseRewardPlan{Name: "New Year", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour), Threshold: 1000, Reward: 100, Cap: 1000}
	require.NoError(t, valid.validate(now))
	for _, mutate := range []func(*EnterpriseRewardPlan){
		func(p *EnterpriseRewardPlan) { p.StartsAt = now },
		func(p *EnterpriseRewardPlan) { p.EndsAt = p.StartsAt },
		func(p *EnterpriseRewardPlan) { p.Name = "  " },
		func(p *EnterpriseRewardPlan) { p.Threshold = 0 },
		func(p *EnterpriseRewardPlan) { p.Reward = -1 },
		func(p *EnterpriseRewardPlan) { p.Reward = 1.001 },
		func(p *EnterpriseRewardPlan) { p.Cap = 1 },
		func(p *EnterpriseRewardPlan) { p.Cap = 1e9 + 1 },
	} {
		v := valid
		mutate(&v)
		require.Error(t, v.validate(now))
	}
}

func newRewardTestService(t *testing.T) (*PaymentService, int64) {
	t.Helper()
	dsn := os.Getenv("MONTHCARD_PAYMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL test server")
	}
	ctx := t.Context()
	root, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	schema := fmt.Sprintf("enterprise_rewards_%d", time.Now().UnixNano())
	_, err = root.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = root.Exec("DROP SCHEMA " + schema + " CASCADE"); _ = root.Close() })
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.Schema.Create(ctx))
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "285_enterprise_recharge_rewards.sql"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	user, err := client.User.Create().SetEmail("enterprise-reward@example.test").SetAccountType(AccountTypeEnterprise).SetPasswordHash("test").Save(ctx)
	require.NoError(t, err)
	return &PaymentService{entClient: client}, user.ID
}

func TestEnterpriseRewardCampaignLifecycle(t *testing.T) {
	s, user := newRewardTestService(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)
	p := EnterpriseRewardPlan{Name: "New Year", StartsAt: now.Add(time.Hour), EndsAt: now.Add(4 * time.Hour), Threshold: 1000, Reward: 100, Cap: 1000}
	c, err := s.CreateEnterpriseReward(ctx, user, p)
	require.NoError(t, err)
	require.Equal(t, "scheduled", c.Status)
	_, err = s.CreateEnterpriseReward(ctx, user, p)
	require.Equal(t, "ENTERPRISE_REWARD_OVERLAP", infraerrors.Reason(err))
	stopped, err := s.StopEnterpriseReward(ctx, user, c.ID)
	require.NoError(t, err)
	require.Equal(t, "stopped", stopped.Status)
	c, err = s.CreateEnterpriseReward(ctx, user, p)
	require.NoError(t, err)
	_, err = s.entClient.ExecContext(ctx, "UPDATE enterprise_recharge_campaigns SET starts_at=$1 WHERE id=$2", now.Add(-time.Hour), c.ID)
	require.NoError(t, err)
	start := now.Add(-time.Hour)
	order := func(amount float64, paidAt time.Time, accountType string) *dbent.PaymentOrder {
		o := createPaymentFulfillmentSubscriptionOrder(t, ctx, s.entClient, OrderStatusRecharging, now)
		o, err := s.entClient.PaymentOrder.UpdateOneID(o.ID).SetUserID(user).SetOrderType(payment.OrderTypeBalance).SetPaidAt(paidAt).
			SetAmount(amount).SetPayAmount(amount + 10).SetProviderSnapshot(map[string]any{"account_type": accountType}).Save(ctx)
		require.NoError(t, err)
		return o
	}
	complete := func(o *dbent.PaymentOrder) error {
		return s.markCompleted(ctx, o, &paymentFulfillmentLease{version: o.UpdatedAt}, "RECHARGE_SUCCESS")
	}
	check := func(principal, earned float64) {
		t.Helper()
		current, err := s.CurrentEnterpriseReward(ctx, user)
		require.NoError(t, err)
		require.NotNil(t, current)
		require.Equal(t, principal, current.Principal)
		require.Equal(t, earned, current.Earned)
		u, err := s.entClient.User.Get(ctx, user)
		require.NoError(t, err)
		require.Equal(t, earned, u.Balance)
		require.Equal(t, earned, u.BonusBalance)
		require.Zero(t, u.TotalRecharged, "gifts must not count as a fresh top-up")
	}
	require.NoError(t, complete(order(5000, now, AccountTypePersonal)))
	require.NoError(t, complete(order(2000, start.Add(-time.Microsecond), AccountTypeEnterprise)))
	require.NoError(t, complete(order(2000, p.EndsAt, AccountTypeEnterprise)))
	check(0, 0)
	first := order(400, start, AccountTypeEnterprise)
	require.NoError(t, complete(first))
	require.NoError(t, complete(first))
	check(400, 0)
	orders := []*dbent.PaymentOrder{order(300, now, AccountTypeEnterprise), order(300, now, AccountTypeEnterprise)}
	var wg sync.WaitGroup
	errs := make(chan error, len(orders))
	for _, o := range orders {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- complete(o) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	check(1000, 100)
	instance, err := s.entClient.PaymentProviderInstance.Create().SetName("refund-test").SetProviderKey(payment.TypeAlipay).SetConfig("{}").SetSupportedTypes("alipay").SetEnabled(true).SetRefundEnabled(true).Save(ctx)
	require.NoError(t, err)
	_, err = s.entClient.PaymentOrder.UpdateOneID(first.ID).SetProviderInstanceID(strconv.FormatInt(instance.ID, 10)).Save(ctx)
	require.NoError(t, err)
	_, early, err := s.PrepareRefund(ctx, first.ID, 100, "review", false, true)
	require.NoError(t, err)
	require.NotNil(t, early)
	require.True(t, early.RequireForce)
	require.Contains(t, early.Warning, "100.00")
	check(1000, 100)
	big := order(10000, now, AccountTypeEnterprise)
	require.NoError(t, complete(big))
	check(11000, 1000)
	refund := func(o *dbent.PaymentOrder, amt float64) *RefundPlan {
		pending, err := s.entClient.PaymentOrder.UpdateOneID(o.ID).SetStatus(OrderStatusRefundPending).SetRefundAmount(amt).Save(ctx)
		require.NoError(t, err)
		return &RefundPlan{Order: pending, OrderID: o.ID, RefundAmount: amt, refundVersion: pending.UpdatedAt, deductionHeld: true}
	}
	plan := refund(big, 9500)
	check(11000, 1000)
	result, err := s.finalizePendingRefundSuccess(ctx, plan)
	require.NoError(t, err)
	require.Equal(t, 900.0, result.RewardReversed)
	_, err = s.finalizePendingRefundSuccess(ctx, plan)
	require.Error(t, err)
	check(1500, 100)
	_, err = s.StopEnterpriseReward(ctx, user, c.ID)
	require.NoError(t, err)
	require.NoError(t, complete(order(2000, time.Now(), AccountTypeEnterprise)))
	current, err := s.CurrentEnterpriseReward(ctx, user)
	require.NoError(t, err)
	require.Nil(t, current)
	// Late delivery uses the original payment date even after the promotion stops.
	late := order(500, now, AccountTypeEnterprise)
	require.NoError(t, complete(late))
	rows, err := s.ListEnterpriseRewards(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, 200.0, rows[0].NetReward)
	require.Equal(t, int64(1), rows[0].RewardedUsers)
	_, err = s.finalizePendingRefundSuccess(ctx, refund(late, 500))
	require.NoError(t, err)
	rows, err = s.ListEnterpriseRewards(ctx)
	require.NoError(t, err)
	require.Equal(t, 100.0, rows[0].NetReward)
}
