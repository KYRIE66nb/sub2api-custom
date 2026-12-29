package monthcard_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/monthcard"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Run all production migrations in a disposable database, because older
// migrations intentionally qualify public. Never migrate a shared test schema.
func paymentFlowDB(t *testing.T) (*sql.DB, *dbent.Client) {
	t.Helper()
	dsn := os.Getenv("MONTHCARD_PAYMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("set MONTHCARD_PAYMENT_TEST_DSN to an isolated PostgreSQL server with CREATEDB")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	name := fmt.Sprintf("monthcard_payment_%d", time.Now().UnixNano())
	_, err = admin.Exec(`CREATE DATABASE ` + name)
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec(`DROP DATABASE ` + name + ` WITH (FORCE)`)
		_ = admin.Close()
	})
	require.NoError(t, repository.ApplyMigrations(context.Background(), db))
	require.NoError(t, repository.ApplyMigrations(context.Background(), db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	return db, client
}

// Bonus includes any temporarily reserved by an image job. Check the persisted
// split separately from the amount available to spend while a hold is open.
func checkWallet(t *testing.T, db *sql.DB, userID int64, available, bonus, frozen float64) {
	t.Helper()
	var gotAvailable, gotBonus, gotFrozen float64
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT balance, bonus_balance, frozen_balance FROM users WHERE id=$1", userID).
		Scan(&gotAvailable, &gotBonus, &gotFrozen))
	require.Equal(t, available, gotAvailable)
	require.Equal(t, bonus, gotBonus)
	require.Equal(t, frozen, gotFrozen)
}

// Exercise the real payment/redeem repositories and refund transport, not just
// the reward calculation. The gateway is local and never contacts a provider.
func TestEnterpriseRewardPaymentAndRefund(t *testing.T) {
	db, client := paymentFlowDB(t)
	ctx := t.Context()
	users := repository.NewUserRepository(client, db)
	redeem := service.NewRedeemService(repository.NewRedeemCodeRepository(client), users, nil, nil, nil, client, nil, nil)
	svc := service.NewPaymentService(client, payment.NewRegistry(), payment.NewDefaultLoadBalancer(client, nil), redeem, nil, nil, users, nil, nil)
	u, err := client.User.Create().SetEmail("enterprise@test.invalid").SetPasswordHash("test").SetAccountType(service.AccountTypeEnterprise).Save(ctx)
	require.NoError(t, err)
	now := time.Now().UTC()
	campaign, err := svc.CreateEnterpriseReward(ctx, u.ID, service.EnterpriseRewardPlan{
		Name: "Enterprise", StartsAt: now.Add(time.Hour), EndsAt: now.Add(3 * time.Hour), Threshold: 1000, Reward: 100, Cap: 1000,
	})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE enterprise_recharge_campaigns SET starts_at=$1 WHERE id=$2", now.Add(-time.Hour), campaign.ID)
	require.NoError(t, err)
	var attempts atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("act") != "refund" || r.FormValue("money") != "600.00" {
			t.Errorf("incorrect refund request: %s", r.URL.Path)
		}
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"msg":"refund successful"}`))
	}))
	t.Cleanup(gateway.Close)
	cfg, err := json.Marshal(map[string]string{"pid": "1001", "pkey": "local-test", "apiBase": gateway.URL,
		"notifyUrl": "https://merchant.test/notify", "returnUrl": "https://merchant.test/return"})
	require.NoError(t, err)
	instance, err := client.PaymentProviderInstance.Create().SetProviderKey(payment.TypeEasyPay).SetName("enterprise-test").
		SetConfig(string(cfg)).SetSupportedTypes(payment.TypeWxpay).SetRefundEnabled(true).SetAllowUserRefund(true).Save(ctx)
	require.NoError(t, err)
	charge := func(code string, amount float64) int64 {
		t.Helper()
		id := strconv.FormatInt(instance.ID, 10)
		o, err := client.PaymentOrder.Create().SetUserID(u.ID).SetUserName("Test").SetUserEmail(u.Email).
			SetOrderType(payment.OrderTypeBalance).SetAmount(amount).SetPayAmount(amount).SetRechargeCode(code).
			SetPaymentType(payment.TypeWxpay).SetOutTradeNo("sub2_" + code).SetPaymentTradeNo("trade_" + code).
			SetProviderInstanceID(id).SetProviderKey(payment.TypeEasyPay).SetProviderSnapshot(map[string]any{
			"provider_instance_id": id, "provider_key": payment.TypeEasyPay, "merchant_id": "1001", "account_type": service.AccountTypeEnterprise, "schema_version": 1,
		}).SetStatus(service.OrderStatusPaid).SetPaidAt(now).SetExpiresAt(now.Add(time.Hour)).
			SetClientIP("127.0.0.1").SetSrcHost("example.test").Save(ctx)
		require.NoError(t, err)
		require.NoError(t, svc.ExecuteBalanceFulfillment(ctx, o.ID))
		require.NoError(t, svc.ExecuteBalanceFulfillment(ctx, o.ID))
		return o.ID
	}
	charge("first", 400)
	checkWallet(t, db, u.ID, 400, 0, 0)
	id := charge("second", 600)
	check := func(balance, earned float64) {
		t.Helper()
		user, err := client.User.Get(ctx, u.ID)
		require.NoError(t, err)
		checkWallet(t, db, u.ID, balance, earned, 0)
		require.Equal(t, 1000.0, user.TotalRecharged)
		progress, err := svc.CurrentEnterpriseReward(ctx, u.ID)
		require.NoError(t, err)
		require.Equal(t, earned, progress.Earned)
	}
	check(1100, 100)
	require.NoError(t, svc.RequestRefund(ctx, id, u.ID, "customer request"))
	_, warning, err := svc.PrepareRefund(ctx, id, 600, "refund", false, true)
	require.NoError(t, err)
	require.True(t, warning.RequireForce)
	require.Zero(t, attempts.Load())
	plan, early, err := svc.PrepareRefund(ctx, id, 600, "refund", true, true)
	require.NoError(t, err)
	require.Nil(t, early)
	result, err := svc.ExecuteRefund(ctx, plan)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, 600.0, result.BalanceDeducted)
	require.Equal(t, 100.0, result.RewardReversed)
	require.Equal(t, int32(1), attempts.Load())
	check(400, 0)
}

func TestRechargeBonusWalletPaymentSpendAndRefund(t *testing.T) {
	db, client := paymentFlowDB(t)
	ctx := t.Context()
	users := repository.NewUserRepository(client, db)
	redeem := service.NewRedeemService(repository.NewRedeemCodeRepository(client), users, nil, nil, nil, client, nil, nil)
	svc := service.NewPaymentService(client, payment.NewRegistry(), payment.NewDefaultLoadBalancer(client, nil), redeem, nil, nil, users, nil, nil)
	u, err := client.User.Create().SetEmail("bonus@test.invalid").SetPasswordHash("test").SetBalance(5).Save(ctx)
	require.NoError(t, err)
	key, err := client.APIKey.Create().SetUserID(u.ID).SetName("wallet").SetKey("local-wallet-test-key").Save(ctx)
	require.NoError(t, err)
	var attempts atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("act") != "refund" || r.FormValue("money") != "100.00" {
			t.Error("a full refund must return only the amount paid to the provider")
		}
		w.Header().Set("Content-Type", "application/json")
		switch attempts.Add(1) {
		case 1:
			_, _ = w.Write([]byte(`{"code":-1,"msg":"declined"}`))
			return
		case 3:
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"code":1,"msg":"refund successful"}`))
	}))
	t.Cleanup(gateway.Close)
	cfg, err := json.Marshal(map[string]string{"pid": "1001", "pkey": "local-test", "apiBase": gateway.URL,
		"notifyUrl": "https://merchant.test/notify", "returnUrl": "https://merchant.test/return"})
	require.NoError(t, err)
	instance, err := client.PaymentProviderInstance.Create().SetProviderKey(payment.TypeEasyPay).SetName("wallet-test").
		SetConfig(string(cfg)).SetSupportedTypes(payment.TypeWxpay).SetRefundEnabled(true).SetAllowUserRefund(true).Save(ctx)
	require.NoError(t, err)
	charge := func(code, mode string, amount, bonus float64) int64 {
		t.Helper()
		id := strconv.FormatInt(instance.ID, 10)
		snapshot := map[string]any{"provider_instance_id": id, "provider_key": payment.TypeEasyPay,
			"merchant_id": "1001", "account_type": service.AccountTypePersonal, "schema_version": 1}
		if mode != "" {
			snapshot["recharge_bonus_mode"] = mode
		}
		o, err := client.PaymentOrder.Create().SetUserID(u.ID).SetUserName("Test").SetUserEmail(u.Email).
			SetOrderType(payment.OrderTypeBalance).SetAmount(amount).SetBonusAmount(bonus).SetPayAmount(amount - bonus).
			SetRechargeCode(code).SetPaymentType(payment.TypeWxpay).SetOutTradeNo("sub2_" + code).SetPaymentTradeNo("trade_" + code).
			SetProviderInstanceID(id).SetProviderKey(payment.TypeEasyPay).SetProviderSnapshot(snapshot).
			SetStatus(service.OrderStatusPaid).SetPaidAt(time.Now()).SetExpiresAt(time.Now().Add(time.Hour)).
			SetClientIP("127.0.0.1").SetSrcHost("example.test").Save(ctx)
		require.NoError(t, err)
		require.NoError(t, svc.ExecuteBalanceFulfillment(ctx, o.ID))
		require.NoError(t, svc.ExecuteBalanceFulfillment(ctx, o.ID))
		return o.ID
	}
	check := func(balance, bonus, frozen float64) {
		t.Helper()
		checkWallet(t, db, u.ID, balance, bonus, frozen)
	}
	check(5, 0, 0)
	id := charge("refund", "bonus", 110, 10)
	check(115, 10, 0)
	refund := func(orderID int64) bool {
		t.Helper()
		plan, early, err := svc.PrepareRefund(ctx, orderID, 110, "test", true, true)
		require.NoError(t, err)
		require.Nil(t, early)
		result, err := svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		return result.Success
	}
	require.False(t, refund(id))
	check(115, 10, 0) // A rejected refund restores the original split.
	charge("discount", "discount", 100, 10)
	check(215, 10, 0)
	require.True(t, refund(id))
	require.Equal(t, int32(2), attempts.Load())
	check(105, 0, 0) // The refunded bonus must not survive alongside other principal.
	charge("legacy", "", 50, 5)
	check(155, 0, 0)
	partial := charge("new", "bonus", 220, 20)
	check(375, 20, 0)
	// Recover the original split from the audit record after an uncertain refund.
	require.False(t, refund(partial))
	check(265, 10, 0)
	pending, err := client.PaymentOrder.Get(ctx, partial)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusRefundPending, pending.Status)
	resolved, err := svc.ConfirmBalanceRefund(ctx, partial, service.ConfirmBalanceRefundInput{
		Outcome: payment.ProviderStatusFailed, UpdatedAt: pending.UpdatedAt, Reference: "confirmed-declined",
	})
	require.NoError(t, err)
	require.True(t, resolved.Resolved)
	check(375, 20, 0)
	require.True(t, refund(partial))
	check(265, 10, 0)

	billing := repository.NewUsageBillingRepository(client, db)
	debit := func(id string, cost float64) *service.UsageBillingCommand {
		return &service.UsageBillingCommand{RequestID: id, APIKeyID: key.ID, UserID: u.ID, BalanceCost: cost}
	}
	once := debit("first", 250)
	for _, want := range []bool{true, false} {
		result, err := billing.Apply(ctx, once)
		require.NoError(t, err)
		require.Equal(t, want, result.Applied)
		check(15, 10, 0)
	}
	hold := func(batch string) *service.BatchImageBalanceHoldCommand {
		t.Helper()
		cmd := &service.BatchImageBalanceHoldCommand{RequestID: service.BatchImageHoldRequestID(batch),
			BatchID: batch, UserID: u.ID, APIKeyID: key.ID, HoldAmount: 12}
		result, err := billing.ReserveBatchImageBalance(ctx, cmd)
		require.NoError(t, err)
		require.True(t, result.Applied)
		check(3, 10, 12)
		wallet, err := users.GetByID(ctx, u.ID)
		require.NoError(t, err)
		require.Zero(t, wallet.CashBalance())
		require.Equal(t, 3.0, wallet.AvailableBonusBalance())
		return cmd
	}
	release := hold("cancel")
	release.RequestID, release.RequestFingerprint = service.BatchImageReleaseRequestID(release.BatchID), ""
	_, err = billing.ReleaseBatchImageBalance(ctx, release)
	require.NoError(t, err)
	check(15, 10, 0)
	capture := hold("complete")
	capture.RequestID, capture.RequestFingerprint = service.BatchImageCaptureRequestID(capture.BatchID), ""
	capture.ActualAmount, capture.Usage = 3, debit(capture.RequestID, 0)
	_, err = billing.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	check(12, 10, 0)

	// Only the excess over the last two dollars of principal consumes bonus.
	outcomes, err := billing.ApplyBatch(ctx, []*service.UsageBillingCommand{debit("a", 1.5), debit("b", 1.25)})
	require.NoError(t, err)
	for _, outcome := range outcomes {
		require.NoError(t, outcome.Err)
		require.True(t, outcome.Result.Applied)
	}
	check(9.25, 9.25, 0)
	cashOrder := charge("again", "bonus", 5, 0)
	check(14.25, 9.25, 0)
	errs := make(chan error, 8)
	for i := range cap(errs) {
		go func() {
			_, err := billing.Apply(ctx, debit(fmt.Sprintf("parallel-%d", i), 1))
			errs <- err
		}()
	}
	for range cap(errs) {
		require.NoError(t, <-errs)
	}
	check(6.25, 6.25, 0)
	require.ErrorContains(t, svc.RequestRefund(ctx, cashOrder, u.ID, "test"), "BALANCE_NOT_ENOUGH")
	require.Equal(t, int32(4), attempts.Load())
	overdraft, err := billing.Apply(ctx, debit("overdraft", 7))
	require.NoError(t, err)
	require.True(t, overdraft.BalanceOverdrafted)
	check(-0.75, 0, 0)
}

func TestMonthCardPaymentFullMigrationsFulfillmentRefundAndRecovery(t *testing.T) {
	db, client := paymentFlowDB(t)
	ctx := context.Background()
	store := monthcard.NewStore(db)
	svc := service.NewPaymentService(client, payment.NewRegistry(), payment.NewDefaultLoadBalancer(client, nil), nil, nil, nil, nil, nil, nil)
	svc.SetMonthCardStore(store)
	var refundCalls atomic.Int32
	refundRequests := make(chan url.Values, 4)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refundCalls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api.php" || r.URL.Query().Get("act") != "refund" {
			t.Errorf("unexpected gateway request: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse refund form: %v", err)
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		refundRequests <- r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"msg":"refund successful"}`))
	}))
	t.Cleanup(gateway.Close)
	assertRefund := func(order *dbent.PaymentOrder, expectedCalls int32) {
		t.Helper()
		require.Equal(t, expectedCalls, refundCalls.Load())
		select {
		case form := <-refundRequests:
			require.Equal(t, order.OutTradeNo, form.Get("out_trade_no"))
			require.Equal(t, "198.00", form.Get("money"))
			require.Equal(t, "1001", form.Get("pid"))
			require.Equal(t, "monthcard-fixture-secret", form.Get("key"))
		default:
			t.Fatal("refund succeeded without a real gateway request")
		}
	}
	g, err := client.Group.Create().SetName("Month card integration").SetPlatform("openai").SetSubscriptionType("subscription").Save(ctx)
	require.NoError(t, err)
	cfg, err := json.Marshal(map[string]string{"pid": "1001", "pkey": "monthcard-fixture-secret", "apiBase": gateway.URL,
		"notifyUrl": "https://merchant.test/notify", "returnUrl": "https://merchant.test/return"})
	require.NoError(t, err)
	inst, err := client.PaymentProviderInstance.Create().SetProviderKey(payment.TypeEasyPay).SetName("fixture").
		SetConfig(string(cfg)).SetSupportedTypes(payment.TypeWxpay).SetRefundEnabled(true).Save(ctx)
	require.NoError(t, err)
	p := monthcard.Product{GroupID: g.ID, Name: "198 month card", PriceCNY: 198, BaseQuotaUSD: 940,
		Tiers: []monthcard.Tier{{Members: 2, QuotaUSD: 960}}, MaxMembers: 2, RecruitmentHours: 48, ForSale: true}
	require.NoError(t, store.SaveProduct(ctx, &p))
	users := make([]*dbent.User, 4)
	for i := range users {
		users[i], err = client.User.Create().SetEmail(fmt.Sprintf("monthcard-%d@example.test", i)).SetPasswordHash("test-only").SetBalance(123).Save(ctx)
		require.NoError(t, err)
	}
	paid := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	newOrder := func(u *dbent.User, purchase *monthcard.Purchase) *dbent.PaymentOrder {
		t.Helper()
		suffix := fmt.Sprintf("%d-%d", u.ID, time.Now().UnixNano())
		o, err := client.PaymentOrder.Create().SetUserID(u.ID).SetUserEmail(u.Email).SetUserName(u.Username).
			SetAmount(198).SetPayAmount(198).SetFeeRate(0).SetRechargeCode("MC-" + suffix).SetOutTradeNo("sub2_" + suffix).
			SetPaymentType(payment.TypeWxpay).SetPaymentTradeNo("gateway_" + suffix).SetProviderInstanceID(strconv.FormatInt(inst.ID, 10)).SetProviderKey(payment.TypeEasyPay).
			SetOrderType(payment.OrderTypeMonthCard).SetStatus(service.OrderStatusPaid).SetPaidAt(paid).
			SetExpiresAt(paid.Add(time.Hour)).SetSubscriptionGroupID(g.ID).SetSubscriptionDays(30).
			SetProviderSnapshot(map[string]any{"schema_version": 1, "provider_instance_id": strconv.FormatInt(inst.ID, 10),
				"provider_key": payment.TypeEasyPay, "merchant_id": "1001", "month_card_purchase": purchase}).
			SetClientIP("127.0.0.1").SetSrcHost("example.test").Save(ctx)
		require.NoError(t, err)
		return o
	}
	create, err := store.PreparePurchase(ctx, users[0].ID, p.ID, "create", "")
	require.NoError(t, err)
	first := newOrder(users[0], create)
	require.NoError(t, svc.ExecuteMonthCardFulfillment(ctx, first.ID))
	require.NoError(t, svc.ExecuteMonthCardFulfillment(ctx, first.ID))
	card, err := store.GetCardByOrder(ctx, first.ID)
	require.NoError(t, err)
	require.True(t, card.StartsAt.Equal(paid))
	require.True(t, card.ExpiresAt.Equal(paid.Add(30*24*time.Hour)))
	join2, err := store.PreparePurchase(ctx, users[1].ID, p.ID, "join", card.TeamCode)
	require.NoError(t, err)
	join3, err := store.PreparePurchase(ctx, users[2].ID, p.ID, "join", card.TeamCode)
	require.NoError(t, err)
	second, missed := newOrder(users[1], join2), newOrder(users[2], join3)
	require.NoError(t, svc.ExecuteMonthCardFulfillment(ctx, second.ID))
	require.Zero(t, refundCalls.Load())
	require.NoError(t, svc.ExecuteMonthCardFulfillment(ctx, missed.ID))
	assertRefund(missed, 1)
	missed, err = client.PaymentOrder.Get(ctx, missed.ID)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusRefunded, missed.Status)
	_, err = store.GetCardByOrder(ctx, missed.ID)
	require.ErrorIs(t, err, monthcard.ErrNotFound)
	u, err := client.User.Get(ctx, users[2].ID)
	require.NoError(t, err)
	require.Equal(t, 123.0, u.Balance)
	_, _, err = svc.PrepareRefund(ctx, first.ID, 99, "partial", false, true)
	require.ErrorContains(t, err, "整单退款")
	plan, early, err := svc.PrepareRefund(ctx, first.ID, 198, "approved full refund", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	require.Equal(t, payment.DeductionTypeNone, plan.DeductionType)
	result, err := svc.ExecuteRefund(ctx, plan)
	require.NoError(t, err)
	require.True(t, result.Success)
	assertRefund(first, 2)
	card, err = store.GetCardByOrder(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, "revoked", card.Status)
	other, err := store.GetCardByOrder(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, 960.0, other.TotalQuotaUSD)
	u, err = client.User.Get(ctx, users[0].ID)
	require.NoError(t, err)
	require.Equal(t, 123.0, u.Balance)

	// Administrators can reconcile an externally verified refund for providers
	// without a query API; no second remote refund or balance credit is issued.
	_, err = client.PaymentOrder.UpdateOneID(second.ID).SetStatus(service.OrderStatusRefundPending).
		SetRefundAmount(198).SetRefundReason("provider response lost").Save(ctx)
	require.NoError(t, err)
	result, err = svc.ConfirmMonthCardRefund(ctx, second.ID, "provider-receipt-verified")
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, int32(2), refundCalls.Load(), "manual confirmation must not send another refund")
	other, err = store.GetCardByOrder(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, "revoked", other.Status)

	// Simulate process exit after a card commit but before completion is saved.
	solo, err := store.PreparePurchase(ctx, users[3].ID, p.ID, "solo", "")
	require.NoError(t, err)
	retry := newOrder(users[3], solo)
	_, err = store.Fulfill(ctx, retry.ID, users[3].ID, paid, solo)
	require.NoError(t, err)
	require.NoError(t, svc.RecoverMonthCardOrders(ctx))
	retry, err = client.PaymentOrder.Get(ctx, retry.ID)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusCompleted, retry.Status)
	cards, err := store.ListCards(ctx, users[3].ID)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.True(t, cards[0].StartsAt.Equal(paid))
	// Simulate process exit after recording REFUNDED and before card revocation.
	_, err = client.PaymentOrder.UpdateOneID(retry.ID).SetStatus(service.OrderStatusRefunded).Save(ctx)
	require.NoError(t, err)
	require.NoError(t, svc.RecoverMonthCardOrders(ctx))
	cards, err = store.ListCards(ctx, users[3].ID)
	require.NoError(t, err)
	require.Equal(t, "revoked", cards[0].Status)
	require.Equal(t, int32(2), refundCalls.Load(), "recovery must not repeat the completed gateway refunds")
}
