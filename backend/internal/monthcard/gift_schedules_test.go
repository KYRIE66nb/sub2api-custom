package monthcard

import (
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func scheduleGift(t *testing.T, s *Store, cutoff, send time.Time, key string) GiftScheduleRequest {
	t.Helper()
	plan := GiftScheduleConfig{GiftConfig: giftConfig(), CutoffAt: cutoff, SendAt: send}
	plan.QuotaUSD = decimal.NewFromInt(200)
	plan.ValidDays = 7
	preview, err := s.PreviewGiftSchedule(t.Context(), plan)
	require.NoError(t, err)
	req := GiftScheduleRequest{GiftScheduleConfig: plan, RequestID: key, PreviewToken: preview.PreviewToken}
	schedule, err := s.CreateGiftSchedule(t.Context(), 30, req)
	require.NoError(t, err)
	require.Equal(t, "scheduled", schedule.Status)
	return req
}

func TestGiftScheduleLocksCutoffAndDeliversExactlyOnce(t *testing.T) {
	s, db := corePostgres(t)
	ctx := t.Context()
	cutoff := time.Date(2027, 1, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	send := cutoff.Add(15 * time.Hour)
	now := cutoff.Add(-time.Hour)
	s.now = func() time.Time { return now }
	p := coreSave(t, s, coreProduct())
	for i := int64(1); i <= 5; i++ {
		giftPaid(t, s, db, i, p)
	}
	giftPaid(t, s, db, 1, p)
	_, err := db.Exec(`UPDATE month_card_cards SET starts_at=$1::timestamptz - interval '720 hours', expires_at=$1 WHERE user_id=2`, cutoff.Add(time.Hour))
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE month_card_cards SET starts_at=$1::timestamptz - interval '720 hours', expires_at=$1 WHERE user_id=3`, cutoff)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE month_card_cards SET frozen_at=starts_at,status='frozen' WHERE user_id=4;
        UPDATE payment_orders SET status='REFUNDED' WHERE user_id=5`)
	require.NoError(t, err)
	req := scheduleGift(t, s, cutoff, send, "scheduled-gift-request")
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	// A purchase after the preview but before midnight must be counted.
	now = cutoff.Add(-time.Second)
	giftPaid(t, s, db, 6, p)
	now = cutoff
	giftPaid(t, s, db, 7, p)
	now = cutoff.Add(2 * time.Hour)
	giftPaid(t, s, db, 8, p)
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	list, total, err := s.ListGiftSchedules(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, "locked", list[0].Status)
	require.Equal(t, 4, list[0].LockedCount)
	batches, _, err := s.ListGiftBatches(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, batches)
	_, err = db.Exec(`UPDATE users SET account_type='enterprise' WHERE id=6`)
	require.NoError(t, err)
	now = send
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RunDueGiftSchedules(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	list, _, err = s.ListGiftSchedules(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "issued", list[0].Status)
	require.Equal(t, 3, list[0].IssuedCount)
	require.NotNil(t, list[0].BatchID)
	var ids string
	require.NoError(t, db.QueryRow(`SELECT string_agg(user_id::text,',' ORDER BY user_id) FROM month_card_cards WHERE gift_batch_id IS NOT NULL`).Scan(&ids))
	require.Equal(t, "1,2,4", ids)
	batches, _, err = s.ListGiftBatches(ctx, 1)
	require.NoError(t, err)
	require.Len(t, batches, 1)
	require.True(t, batches[0].ExpiresAt.Equal(send.Add(7*24*time.Hour)))
	replay, err := s.CreateGiftSchedule(ctx, 30, req)
	require.NoError(t, err)
	require.Equal(t, list[0].ID, replay.ID)
	require.Error(t, s.CancelGiftSchedule(ctx, 30, replay.ID))
	_, err = s.CreateGiftSchedule(ctx, 29, req)
	require.Error(t, err)
	require.NoError(t, s.RunDueGiftSchedules(ctx))
}

func TestGiftSchedulePreviewCancellationAndRetry(t *testing.T) {
	s, db := corePostgres(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.now = func() time.Time { return now }
	cutoff := now.Add(5 * time.Minute)
	send := cutoff.Add(time.Hour)
	p := coreSave(t, s, coreProduct())
	cfg := GiftScheduleConfig{GiftConfig: giftConfig(), CutoffAt: cutoff, SendAt: send}
	for _, invalid := range []GiftScheduleConfig{
		{GiftConfig: giftConfig(), CutoffAt: now, SendAt: send},
		{GiftConfig: giftConfig(), CutoffAt: cutoff, SendAt: cutoff.Add(-time.Minute)},
	} {
		_, err := s.PreviewGiftSchedule(ctx, invalid)
		require.ErrorIs(t, err, ErrInvalid)
	}
	preview, err := s.PreviewGiftSchedule(ctx, cfg)
	require.NoError(t, err)
	require.Zero(t, preview.RecipientCount)
	req := GiftScheduleRequest{GiftScheduleConfig: cfg, RequestID: "preview-change-test", PreviewToken: preview.PreviewToken}
	giftPaid(t, s, db, 1, p)
	_, err = s.CreateGiftSchedule(ctx, 30, req)
	require.ErrorIs(t, err, ErrGiftPreviewChanged)
	original := scheduleGift(t, s, cutoff, send, "cancel-gift-request")
	other := original
	other.RequestID = "another-request-id"
	_, err = s.CreateGiftSchedule(ctx, 30, other)
	require.ErrorIs(t, err, ErrInvalid)
	require.NoError(t, s.CancelGiftSchedule(ctx, 30, 1))
	_, err = s.CreateGiftSchedule(ctx, 30, other)
	require.NoError(t, err)
	now = send
	_, err = db.Exec(`UPDATE groups SET status='disabled' WHERE id=2`)
	require.NoError(t, err)
	require.Error(t, s.RunDueGiftSchedules(ctx))
	list, _, err := s.ListGiftSchedules(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "retrying", list[0].Status)
	require.Equal(t, "cancelled", list[1].Status)
	require.EqualValues(t, 30, *list[1].CancelledBy)
	require.Equal(t, 1, list[0].LockedCount)
	batches, _, err := s.ListGiftBatches(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, batches)
	_, err = db.Exec(`UPDATE groups SET status='active' WHERE id=2`)
	require.NoError(t, err)
	now = now.Add(time.Minute)
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	batches, _, err = s.ListGiftBatches(ctx, 1)
	require.NoError(t, err)
	require.Len(t, batches, 1)
	require.Equal(t, 1, batches[0].RecipientCount)
}

func TestGiftScheduleUsesFrozenStateAtCutoffOnLateWake(t *testing.T) {
	s, db := corePostgres(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.now = func() time.Time { return now }
	ctx := t.Context()
	p := coreSave(t, s, coreProduct())
	card := giftPaid(t, s, db, 1, p)
	second := giftPaid(t, s, db, 2, p)
	_, err := s.SetFrozen(ctx, 1, card.ID, true)
	require.NoError(t, err)
	cutoff := now.Add(time.Hour)
	cfg := GiftScheduleConfig{GiftConfig: giftConfig(), CutoffAt: cutoff, SendAt: cutoff.Add(time.Hour)}
	cfg.IncludeFrozen = false
	preview, err := s.PreviewGiftSchedule(ctx, cfg)
	require.NoError(t, err)
	require.Equal(t, 1, preview.RecipientCount)
	_, err = s.CreateGiftSchedule(ctx, 30, GiftScheduleRequest{GiftScheduleConfig: cfg, RequestID: "thaw-after-cutoff", PreviewToken: preview.PreviewToken})
	require.NoError(t, err)
	now = cutoff.Add(time.Second)
	_, err = s.SetFrozen(ctx, 1, card.ID, false)
	require.NoError(t, err)
	_, err = s.SetFrozen(ctx, 2, second.ID, true)
	require.NoError(t, err)
	now = now.Add(time.Second)
	_, err = s.SetFrozen(ctx, 2, second.ID, false)
	require.NoError(t, err)
	now = cfg.SendAt
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	var ids string
	require.NoError(t, db.QueryRow(`SELECT string_agg(user_id::text,',' ORDER BY user_id) FROM month_card_cards WHERE gift_batch_id IS NOT NULL`).Scan(&ids))
	require.Equal(t, "2", ids)
}

func TestGiftScheduleCancelAfterLockAndEmptyAudience(t *testing.T) {
	s, _ := corePostgres(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.now = func() time.Time { return now }
	cutoff := now.Add(time.Minute)
	send := cutoff.Add(time.Hour)
	scheduleGift(t, s, cutoff, send, "gift-locked-cancel")
	scheduleGift(t, s, send, send, "gift-empty-at-delivery")
	now = cutoff
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	require.NoError(t, s.CancelGiftSchedule(ctx, 30, 1))
	now = send
	require.NoError(t, s.RunDueGiftSchedules(ctx))
	list, _, err := s.ListGiftSchedules(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "issued", list[0].Status)
	require.Nil(t, list[0].BatchID)
	require.Equal(t, 0, list[0].IssuedCount)
	require.Equal(t, "cancelled", list[1].Status)
}
