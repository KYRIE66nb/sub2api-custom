package monthcard

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

type GiftScheduleConfig struct {
	GiftConfig
	CutoffAt time.Time `json:"cutoff_at"`
	SendAt   time.Time `json:"send_at"`
}

type GiftScheduleRequest struct {
	GiftScheduleConfig
	RequestID    string `json:"request_id"`
	PreviewToken string `json:"preview_token"`
}

type GiftSchedule struct {
	GiftScheduleConfig
	ID           int64      `json:"id"`
	GroupName    string     `json:"group_name"`
	ActorUserID  int64      `json:"actor_user_id"`
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
	PreviewCount int        `json:"preview_count"`
	LockedAt     *time.Time `json:"locked_at,omitempty"`
	LockedCount  int        `json:"locked_count"`
	IssuedAt     *time.Time `json:"issued_at,omitempty"`
	IssuedCount  int        `json:"issued_count"`
	BatchID      *int64     `json:"batch_id,omitempty"`
	CancelledAt  *time.Time `json:"cancelled_at,omitempty"`
	CancelledBy  *int64     `json:"cancelled_by,omitempty"`
	RetryAt      *time.Time `json:"retry_at,omitempty"`
}

const giftScheduleSelect = `SELECT s.id,s.actor_user_id,s.created_at,s.name,s.group_id,g.name,
	COALESCE(s.source_group_id,0),s.include_frozen,s.quota_usd,s.valid_days,s.cutoff_at,s.send_at,s.preview_count,
	s.locked_at,s.locked_count,s.issued_at,s.issued_count,s.batch_id,s.cancelled_at,s.cancelled_by,s.retry_at
	FROM month_card_gift_schedules s JOIN groups g ON g.id=s.group_id`

func scanGiftSchedule(row rowScanner) (*GiftSchedule, error) {
	var x GiftSchedule
	err := row.Scan(&x.ID, &x.ActorUserID, &x.CreatedAt, &x.Name, &x.GroupID, &x.GroupName,
		&x.SourceGroupID, &x.IncludeFrozen, &x.QuotaUSD, &x.ValidDays, &x.CutoffAt, &x.SendAt, &x.PreviewCount,
		&x.LockedAt, &x.LockedCount, &x.IssuedAt, &x.IssuedCount, &x.BatchID, &x.CancelledAt, &x.CancelledBy, &x.RetryAt)
	if err != nil {
		return nil, notFound(err)
	}
	switch {
	case x.CancelledAt != nil:
		x.Status = "cancelled"
	case x.IssuedAt != nil:
		x.Status = "issued"
	case x.RetryAt != nil:
		x.Status = "retrying"
	case x.LockedAt != nil:
		x.Status = "locked"
	default:
		x.Status = "scheduled"
	}
	return &x, nil
}

// Use the eligibility instant rather than worker wake-up time. A card starting
// exactly at midnight belongs to the new sale, and does not qualify.
const scheduledGiftAudience = `SELECT u.id FROM users u
	WHERE u.status='active' AND u.account_type='personal' AND u.deleted_at IS NULL
	AND EXISTS (SELECT 1 FROM month_card_cards c JOIN payment_orders o ON o.id=c.order_id
		WHERE c.user_id=u.id AND o.user_id=u.id AND c.starts_at<$1
		AND ($2::bigint=0 OR c.group_id=$2)
		AND o.status IN ('COMPLETED','REFUND_FAILED') AND c.deleted_at IS NULL
		AND c.status IN ('active','frozen','expired')
		AND ($3 OR ((c.frozen_at IS NULL OR c.frozen_at>$1)
			AND NOT EXISTS (SELECT 1 FROM month_card_gift_frozen_at_cutoff f WHERE f.schedule_id=$4 AND f.card_id=c.id)))
		AND c.expires_at+c.paused_us*INTERVAL '1 microsecond'>LEAST(c.frozen_at,$1))`

func giftScheduleHash(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func previewSchedule(ctx context.Context, q queryer, cfg GiftScheduleConfig, now time.Time) (*GiftPreview, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.CutoffAt.Truncate(time.Microsecond).After(now) || cfg.SendAt.Before(cfg.CutoffAt) {
		return nil, fmt.Errorf("%w: 资格截止时间须晚于当前时间，发放时间不得早于资格截止时间", ErrInvalid)
	}
	if _, _, err := giftGroup(ctx, q, cfg.GroupID); err != nil {
		return nil, err
	}
	if cfg.SourceGroupID != 0 {
		if _, _, err := giftGroup(ctx, q, cfg.SourceGroupID); err != nil {
			return nil, err
		}
	}
	var count int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+scheduledGiftAudience+`) recipients`, cfg.CutoffAt, cfg.SourceGroupID, cfg.IncludeFrozen, 0).Scan(&count); err != nil {
		return nil, err
	}
	token := giftScheduleHash(struct {
		Config GiftScheduleConfig
		Count  int
	}{cfg, count})
	return &GiftPreview{RecipientCount: count, TotalQuotaUSD: cfg.QuotaUSD.Mul(decimal.NewFromInt(int64(count))), PreviewToken: token}, nil
}

func (s *Store) PreviewGiftSchedule(ctx context.Context, cfg GiftScheduleConfig) (*GiftPreview, error) {
	return previewSchedule(ctx, s.db, cfg, s.now())
}

func (s *Store) CreateGiftSchedule(ctx context.Context, actor int64, req GiftScheduleRequest) (*GiftSchedule, error) {
	if actor <= 0 || !giftRequestID.MatchString(req.RequestID) || len(req.PreviewToken) != 64 {
		return nil, ErrInvalid
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	hash := giftScheduleHash(req)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "gift-schedule:"+req.RequestID); err != nil {
		return nil, err
	}
	var id int64
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT id,actor_user_id=$2 AND request_hash=$3 FROM month_card_gift_schedules WHERE request_id=$1`, req.RequestID, actor, hash).Scan(&id, &matches)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		now := s.now().UTC().Truncate(time.Microsecond)
		preview, e := previewSchedule(ctx, tx, req.GiftScheduleConfig, now)
		if e != nil {
			return nil, e
		}
		if preview.PreviewToken != req.PreviewToken {
			return nil, ErrGiftPreviewChanged
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO month_card_gift_schedules(request_id,request_hash,actor_user_id,created_at,name,group_id,source_group_id,
			include_frozen,quota_usd,valid_days,cutoff_at,send_at,preview_count)
			VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,0),$8,$9,$10,$11,$12,$13)
			ON CONFLICT DO NOTHING RETURNING id`, req.RequestID, hash, actor, now, req.Name, req.GroupID, req.SourceGroupID, req.IncludeFrozen, req.QuotaUSD, req.ValidDays, req.CutoffAt, req.SendAt, preview.RecipientCount).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: 该订阅分组和资格截止时间已有赠卡计划，请核对现有计划", ErrInvalid)
		}
		if err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case !matches:
		return nil, ErrGiftPreviewChanged
	}
	schedule, err := scanGiftSchedule(tx.QueryRowContext(ctx, giftScheduleSelect+` WHERE s.id=$1`, id))
	if err != nil {
		return nil, err
	}
	return schedule, tx.Commit()
}

func (s *Store) ListGiftSchedules(ctx context.Context, page int) ([]GiftSchedule, int64, error) {
	if page < 1 || page > 1000000 {
		return nil, 0, ErrInvalid
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM month_card_gift_schedules`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, giftScheduleSelect+` ORDER BY (s.cancelled_at IS NULL AND s.issued_at IS NULL) DESC, s.id DESC LIMIT 20 OFFSET $1`, (page-1)*20)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	items := []GiftSchedule{}
	for rows.Next() {
		schedule, e := scanGiftSchedule(rows)
		if e != nil {
			return nil, 0, e
		}
		items = append(items, *schedule)
	}
	return items, total, rows.Err()
}

func (s *Store) CancelGiftSchedule(ctx context.Context, actor, id int64) error {
	if id <= 0 || actor <= 0 {
		return ErrInvalid
	}
	res, err := s.db.ExecContext(ctx, `UPDATE month_card_gift_schedules SET cancelled_at=$2,cancelled_by=$3,retry_at=NULL
		WHERE id=$1 AND issued_at IS NULL AND cancelled_at IS NULL`, id, s.now(), actor)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: 赠卡计划已结束或不存在", ErrInvalid)
	}
	return nil
}

// RunDueGiftSchedules commits the roster before attempting delivery. Concurrent
// replicas skip busy rows; a failed delivery never re-evaluates the audience.
func (s *Store) RunDueGiftSchedules(ctx context.Context) error {
	var failures []error
	for range 32 {
		found, err := s.runGiftSchedule(ctx)
		if err != nil {
			failures = append(failures, err)
		}
		if !found || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(failures...)
}

func (s *Store) runGiftSchedule(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.now().UTC().Truncate(time.Microsecond)
	x, err := scanGiftSchedule(tx.QueryRowContext(ctx, giftScheduleSelect+`
		WHERE s.issued_at IS NULL AND s.cancelled_at IS NULL AND s.cutoff_at<=$1
		  AND (s.retry_at IS NULL OR s.retry_at<=$1) AND (s.locked_at IS NULL OR s.send_at<=$1)
		ORDER BY (s.locked_at IS NOT NULL),s.cutoff_at,s.id LIMIT 1 FOR UPDATE OF s SKIP LOCKED`, now))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `SAVEPOINT gift_attempt`); err != nil {
		return false, err
	}
	if x.LockedAt == nil {
		err = lockGiftRoster(ctx, tx, x, now)
	} else {
		err = deliverGiftRoster(ctx, tx, x, now)
	}
	if err != nil {
		// Preserve the schedule lock while rolling back all card/roster writes.
		if _, e := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT gift_attempt`); e != nil {
			return false, errors.Join(err, e)
		}
		if _, e := tx.ExecContext(ctx, `UPDATE month_card_gift_schedules SET retry_at=$2 WHERE id=$1`, x.ID, now.Add(time.Minute)); e != nil {
			return false, errors.Join(err, e)
		}
		err = fmt.Errorf("gift schedule %d: %w", x.ID, err)
	}
	if e := tx.Commit(); e != nil {
		return false, errors.Join(err, e)
	}
	return true, err
}

func lockGiftRoster(ctx context.Context, tx *sql.Tx, x *GiftSchedule, now time.Time) error {
	policy, err := readFreezePolicy(ctx, tx, false)
	if err != nil {
		return err
	}
	if !policyActive(policy, x.CutoffAt) && !policyActive(policy, now) {
		if err = thawFrozenCards(ctx, tx, freezeThawAt(policy, now), now); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO month_card_gift_recipients(schedule_id,user_id)
		SELECT $4,id FROM (`+scheduledGiftAudience+`) eligible`, x.CutoffAt, x.SourceGroupID, x.IncludeFrozen, x.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE month_card_gift_schedules SET locked_at=$2,locked_count=$3,retry_at=NULL WHERE id=$1`, x.ID, now, n)
	return err
}

func deliverGiftRoster(ctx context.Context, tx *sql.Tx, x *GiftSchedule, now time.Time) error {
	// Never grant personal cards to disabled, deleted, or converted accounts.
	// Natural expirations between cutoff and send do not remove eligibility.
	rows, err := tx.QueryContext(ctx, `SELECT u.id FROM month_card_gift_recipients r JOIN users u ON u.id=r.user_id
		WHERE r.schedule_id=$1 AND u.status='active' AND u.account_type='personal' AND u.deleted_at IS NULL
		ORDER BY u.id FOR UPDATE OF u`, x.ID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0, x.LockedCount)
	for rows.Next() {
		var uid int64
		if err = rows.Scan(&uid); err != nil {
			return err
		}
		ids = append(ids, uid)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var batchID *int64
	if len(ids) > 0 {
		// The colon keeps scheduled receipt IDs outside the manual API's alphabet.
		req := GiftIssue{GiftConfig: x.GiftConfig, RequestID: fmt.Sprintf("scheduled:%d", x.ID)}
		batch, e := issueGiftBatch(ctx, tx, x.ActorUserID, req, giftFingerprint(req.GiftConfig, ids), ids, now)
		if e != nil {
			return e
		}
		batchID = &batch.ID
	}
	_, err = tx.ExecContext(ctx, `UPDATE month_card_gift_schedules SET issued_at=$2,issued_count=$3,batch_id=$4,retry_at=NULL WHERE id=$1`, x.ID, now, len(ids), batchID)
	return err
}
