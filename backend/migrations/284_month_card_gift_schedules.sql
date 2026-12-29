-- Plans and their fixed audience are separate from immediately usable gift batches.
CREATE TABLE month_card_gift_schedules (
    id BIGSERIAL PRIMARY KEY,
    request_id VARCHAR(80) NOT NULL UNIQUE,
    request_hash VARCHAR(64) NOT NULL,
    actor_user_id BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    name VARCHAR(100) NOT NULL,
    group_id BIGINT NOT NULL REFERENCES groups(id),
    source_group_id BIGINT REFERENCES groups(id),
    include_frozen BOOLEAN NOT NULL,
    quota_usd NUMERIC(20,8) NOT NULL CHECK (quota_usd > 0),
    valid_days INTEGER NOT NULL CHECK (valid_days BETWEEN 1 AND 365),
    cutoff_at TIMESTAMPTZ NOT NULL CHECK (cutoff_at > created_at),
    send_at TIMESTAMPTZ NOT NULL CHECK (send_at >= cutoff_at),
    preview_count INTEGER NOT NULL CHECK (preview_count >= 0),
    locked_at TIMESTAMPTZ,
    locked_count INTEGER NOT NULL DEFAULT 0 CHECK (locked_count >= 0),
    issued_at TIMESTAMPTZ,
    issued_count INTEGER NOT NULL DEFAULT 0 CHECK (issued_count BETWEEN 0 AND locked_count),
    batch_id BIGINT UNIQUE REFERENCES month_card_gift_batches(id),
    cancelled_at TIMESTAMPTZ,
    cancelled_by BIGINT,
    retry_at TIMESTAMPTZ,
    CHECK (locked_at IS NULL OR locked_at >= cutoff_at),
    CHECK (issued_at IS NULL OR (locked_at IS NOT NULL AND issued_at >= send_at AND cancelled_at IS NULL)),
    CHECK ((batch_id IS NOT NULL) = (issued_count > 0)),
    CHECK ((cancelled_at IS NULL) = (cancelled_by IS NULL))
);
-- Re-submitting a plan from another tab must not double the funded audience.
CREATE UNIQUE INDEX month_card_gift_schedules_dedupe
    ON month_card_gift_schedules(group_id, cutoff_at) WHERE cancelled_at IS NULL;
CREATE INDEX month_card_gift_schedules_due
    ON month_card_gift_schedules(cutoff_at, send_at) WHERE issued_at IS NULL AND cancelled_at IS NULL;
CREATE TABLE month_card_gift_recipients (
    schedule_id BIGINT NOT NULL REFERENCES month_card_gift_schedules(id),
    user_id BIGINT NOT NULL,
    PRIMARY KEY (schedule_id, user_id)
);

-- A thaw clears frozen_at, even if the cutoff passed while the worker was
-- stopped. Remember only intervals crossing a still-unlocked exclusion window.
CREATE TABLE month_card_gift_frozen_at_cutoff (
    schedule_id BIGINT NOT NULL REFERENCES month_card_gift_schedules(id),
    card_id BIGINT NOT NULL,
    PRIMARY KEY (schedule_id, card_id)
);
CREATE FUNCTION month_card_gift_capture_thaw() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO month_card_gift_frozen_at_cutoff(schedule_id, card_id)
        SELECT id, OLD.id FROM month_card_gift_schedules
        WHERE cancelled_at IS NULL AND issued_at IS NULL AND locked_at IS NULL AND NOT include_frozen
          AND (source_group_id IS NULL OR source_group_id = OLD.group_id)
          AND cutoff_at >= OLD.frozen_at AND cutoff_at < NEW.thawed_at
        ON CONFLICT DO NOTHING;
    RETURN NEW;
END $$;
CREATE TRIGGER month_card_gift_capture_thaw_trigger AFTER UPDATE OF frozen_at ON month_card_cards
    FOR EACH ROW WHEN (OLD.frozen_at IS NOT NULL AND NEW.frozen_at IS NULL AND NEW.status = 'active')
    EXECUTE FUNCTION month_card_gift_capture_thaw();
