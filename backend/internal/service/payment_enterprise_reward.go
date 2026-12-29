package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

type EnterpriseRewardPlan struct {
	Name      string    `json:"name"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	Threshold float64   `json:"threshold"`
	Reward    float64   `json:"reward"`
	Cap       float64   `json:"cap"`
}

type EnterpriseRewardCampaign struct {
	EnterpriseRewardPlan
	ID            int64      `json:"id"`
	Status        string     `json:"status"`
	StoppedAt     *time.Time `json:"stopped_at"`
	RewardedUsers int64      `json:"rewarded_users"`
	NetReward     float64    `json:"net_reward"`
}

type EnterpriseRewardProgress struct {
	EnterpriseRewardPlan
	Principal float64 `json:"principal"`
	Earned    float64 `json:"earned"`
}

func (p EnterpriseRewardPlan) validate(now time.Time) error {
	if strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 80 {
		return infraerrors.BadRequest("ENTERPRISE_REWARD_NAME", "活动名称须为 1 至 80 个字符")
	}
	if !p.StartsAt.After(now) || !p.EndsAt.After(p.StartsAt) {
		return infraerrors.BadRequest("ENTERPRISE_REWARD_WINDOW", "活动开始时间必须晚于当前时间，结束时间必须晚于开始时间")
	}
	for _, v := range []float64{p.Threshold, p.Reward, p.Cap} {
		if v <= 0 || v > 1e9 || math.IsNaN(v) || decimal.NewFromFloat(v).Exponent() < -2 {
			return infraerrors.BadRequest("ENTERPRISE_REWARD_AMOUNT", "金额必须为正数，最多两位小数且不超过 10 亿")
		}
	}
	if p.Cap < p.Reward {
		return infraerrors.BadRequest("ENTERPRISE_REWARD_CAP", "每人赠送上限不能低于每档赠额")
	}
	return nil
}

func (s *PaymentService) CreateEnterpriseReward(ctx context.Context, actor int64, p EnterpriseRewardPlan) (*EnterpriseRewardCampaign, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.StartsAt, p.EndsAt = p.StartsAt.UTC().Truncate(time.Microsecond), p.EndsAt.UTC().Truncate(time.Microsecond)
	if err := p.validate(time.Now()); err != nil {
		return nil, err
	}
	var id int64
	err := enterpriseQueryOne(ctx, s.entClient, `INSERT INTO enterprise_recharge_campaigns(name,starts_at,ends_at,threshold,reward,cap,created_by)
 VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, []any{p.Name, p.StartsAt, p.EndsAt, p.Threshold, p.Reward, p.Cap, actor}, &id)
	if err != nil {
		var sqlErr interface{ SQLState() string }
		if errors.As(err, &sqlErr) && sqlErr.SQLState() == "23P01" {
			return nil, infraerrors.Conflict("ENTERPRISE_REWARD_OVERLAP", "活动时间与已有企业充值活动重叠，请刷新后重试")
		}
		return nil, err
	}
	return s.getEnterpriseReward(ctx, id)
}

func (s *PaymentService) StopEnterpriseReward(ctx context.Context, actor, id int64) (*EnterpriseRewardCampaign, error) {
	if id <= 0 {
		return nil, infraerrors.BadRequest("INVALID_ID", "活动编号无效")
	}
	res, err := s.entClient.ExecContext(ctx, `UPDATE enterprise_recharge_campaigns SET stopped_at=clock_timestamp(),stopped_by=$1
 WHERE id=$2 AND stopped_at IS NULL AND ends_at>clock_timestamp()`, actor, id)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, infraerrors.Conflict("ENTERPRISE_REWARD_INACTIVE", "活动不存在或已结束，请刷新列表")
	}
	return s.getEnterpriseReward(ctx, id)
}

func (s *PaymentService) getEnterpriseReward(ctx context.Context, id int64) (*EnterpriseRewardCampaign, error) {
	items, err := s.enterpriseRewards(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, infraerrors.NotFound("ENTERPRISE_REWARD_NOT_FOUND", "活动不存在")
	}
	return &items[0], nil
}

func (s *PaymentService) ListEnterpriseRewards(ctx context.Context) ([]EnterpriseRewardCampaign, error) {
	return s.enterpriseRewards(ctx, 0)
}

func (s *PaymentService) enterpriseRewards(ctx context.Context, id int64) ([]EnterpriseRewardCampaign, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT c.id,c.name,c.starts_at,c.ends_at,c.threshold,c.reward,c.cap,c.stopped_at,
 CASE WHEN c.stopped_at IS NOT NULL THEN 'stopped' WHEN now()<c.starts_at THEN 'scheduled'
 WHEN now()>=c.ends_at THEN 'ended' ELSE 'active' END,
 count(t.user_id) FILTER (WHERE t.earned>0),coalesce(sum(t.earned),0)
 FROM enterprise_recharge_campaigns c
 LEFT JOIN LATERAL (SELECT user_id,sum(reward_delta) earned FROM enterprise_recharge_reward_events
 WHERE campaign_id=c.id GROUP BY user_id) t ON TRUE
 WHERE ($1::bigint=0 OR c.id=$1) GROUP BY c.id ORDER BY c.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []EnterpriseRewardCampaign{}
	for rows.Next() {
		var c EnterpriseRewardCampaign
		if err := rows.Scan(&c.ID, &c.Name, &c.StartsAt, &c.EndsAt, &c.Threshold, &c.Reward, &c.Cap, &c.StoppedAt, &c.Status, &c.RewardedUsers, &c.NetReward); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CurrentEnterpriseReward never exposes another account's totals or future campaigns.
func (s *PaymentService) CurrentEnterpriseReward(ctx context.Context, userID int64) (*EnterpriseRewardProgress, error) {
	var p EnterpriseRewardProgress
	err := enterpriseQueryOne(ctx, s.entClient, `SELECT c.name,c.starts_at,c.ends_at,c.threshold,c.reward,c.cap,
 coalesce(sum(e.principal_delta),0),coalesce(sum(e.reward_delta),0)
 FROM enterprise_recharge_campaigns c
 JOIN users u ON u.id=$1 AND u.account_type='enterprise' AND u.deleted_at IS NULL
 LEFT JOIN enterprise_recharge_reward_events e ON e.campaign_id=c.id AND e.user_id=u.id
 WHERE c.stopped_at IS NULL AND c.starts_at<=now() AND now()<c.ends_at
 GROUP BY c.id`, []any{userID}, &p.Name, &p.StartsAt, &p.EndsAt, &p.Threshold, &p.Reward, &p.Cap, &p.Principal, &p.Earned)
	if errors.Is(err, ErrUserNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func isEnterpriseTopUp(o *dbent.PaymentOrder) bool {
	return o != nil && o.OrderType == payment.OrderTypeBalance && paymentOrderAccountType(o) == AccountTypeEnterprise && o.PaidAt != nil
}

func enterpriseRewardEarned(principal, threshold, reward, cap decimal.Decimal) decimal.Decimal {
	steps, _ := principal.QuoRem(threshold, 0)
	return decimal.Min(steps.Mul(reward), cap)
}

// A preview cannot reserve the result: intervening purchases and refunds can
// move the user to another tier while the payment provider processes a refund.
func (s *PaymentService) enterpriseRewardRefundPreview(ctx context.Context, o *dbent.PaymentOrder, amount float64) (decimal.Decimal, bool, error) {
	if !isEnterpriseTopUp(o) || paymentIsUnfulfilledAccountChange(o) {
		return decimal.Zero, false, nil
	}
	var remaining, previous, threshold, reward, cap decimal.Decimal
	err := enterpriseQueryOne(ctx, s.entClient, `SELECT SUM(e.principal_delta)-LEAST(original.principal_delta,$3::numeric),
 SUM(e.reward_delta),c.threshold,c.reward,c.cap
 FROM enterprise_recharge_reward_events original
 JOIN enterprise_recharge_campaigns c ON c.id=original.campaign_id
 JOIN enterprise_recharge_reward_events e ON e.campaign_id=c.id AND e.user_id=original.user_id
 WHERE original.order_id=$1 AND original.user_id=$2 AND original.kind='payment'
 GROUP BY c.id,original.principal_delta`, []any{o.ID, o.UserID, decimal.NewFromFloat(amount).Round(2)}, &remaining, &previous, &threshold, &reward, &cap)
	if errors.Is(err, ErrUserNotFound) {
		return decimal.Zero, false, nil
	}
	if err != nil {
		return decimal.Zero, false, err
	}
	return previous.Sub(enterpriseRewardEarned(remaining, threshold, reward, cap)), true, nil
}

// Called after the order state transition while holding the user's FOR UPDATE
// lock. Other orders for that user serialize on the same lock before this read.
// Only completed principal counts. A refund reverses its own contribution even
// after the campaign ended, never a pending or unsuccessful payment.
func reconcileEnterpriseReward(ctx context.Context, client *dbent.Client, o *dbent.PaymentOrder, refund bool) (decimal.Decimal, error) {
	if !isEnterpriseTopUp(o) || paymentIsUnfulfilledAccountChange(o) {
		return decimal.Zero, nil
	}
	var campaignID int64
	var principalDelta, threshold, reward, cap decimal.Decimal
	kind := "payment"
	var err error
	if refund {
		kind = "refund"
		err = enterpriseQueryOne(ctx, client, `SELECT c.id,-LEAST(e.principal_delta,p.refund_amount),c.threshold,c.reward,c.cap
 FROM enterprise_recharge_reward_events e JOIN enterprise_recharge_campaigns c ON c.id=e.campaign_id
 JOIN payment_orders p ON p.id=e.order_id AND p.user_id=e.user_id
 WHERE e.order_id=$1 AND e.user_id=$2 AND e.kind='payment' AND p.refund_amount>0`,
			[]any{o.ID, o.UserID}, &campaignID, &principalDelta, &threshold, &reward, &cap)
	} else {
		err = enterpriseQueryOne(ctx, client, `SELECT c.id,p.amount-p.bonus_amount,c.threshold,c.reward,c.cap
 FROM enterprise_recharge_campaigns c JOIN payment_orders p ON p.paid_at>=c.starts_at AND p.paid_at<c.ends_at
 WHERE p.id=$1 AND p.user_id=$2 AND p.amount>p.bonus_amount AND (c.stopped_at IS NULL OR p.paid_at<c.stopped_at)
 FOR SHARE OF c`, []any{o.ID, o.UserID}, &campaignID, &principalDelta, &threshold, &reward, &cap)
	}
	if errors.Is(err, ErrUserNotFound) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, err
	}
	var principal, previous decimal.Decimal
	if err = enterpriseQueryOne(ctx, client, `SELECT coalesce(sum(principal_delta),0),coalesce(sum(reward_delta),0)
 FROM enterprise_recharge_reward_events WHERE campaign_id=$1 AND user_id=$2`, []any{campaignID, o.UserID}, &principal, &previous); err != nil {
		return decimal.Zero, err
	}
	principal = principal.Add(principalDelta)
	delta := enterpriseRewardEarned(principal, threshold, reward, cap).Sub(previous)
	_, err = client.ExecContext(ctx, `INSERT INTO enterprise_recharge_reward_events(campaign_id,user_id,order_id,kind,principal_delta,reward_delta)
 VALUES($1,$2,$3,$4,$5,$6)`, campaignID, o.UserID, o.ID, kind, principalDelta, delta)
	if err != nil || delta.IsZero() {
		return decimal.Zero, err
	}
	// Neither total_recharged nor the redeem/affiliate pipelines may count a gift.
	// Do not clamp a clawback to zero: spending a gift must not make it refundable.
	if _, err = client.ExecContext(ctx, `UPDATE users SET balance=balance+$2,
 bonus_balance=GREATEST(0,bonus_balance+$2),updated_at=NOW() WHERE id=$1`, o.UserID, delta); err != nil {
		return decimal.Zero, err
	}
	detail, err := json.Marshal(map[string]any{"campaign_id": campaignID, "net_principal": principal, "reward_delta": delta, "net_reward": previous.Add(delta)})
	if err != nil {
		return decimal.Zero, err
	}
	action := "ENTERPRISE_REWARD"
	if refund {
		action = "ENTERPRISE_REWARD_REVERSAL"
	}
	_, err = client.PaymentAuditLog.Create().SetOrderID(strconv.FormatInt(o.ID, 10)).SetAction(action).SetDetail(string(detail)).SetOperator("system").Save(ctx)
	return delta, err
}
