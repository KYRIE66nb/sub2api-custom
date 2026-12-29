-- A stopped campaign retains its original cut-off for delayed callbacks and refunds.
CREATE TABLE IF NOT EXISTS enterprise_recharge_campaigns (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(80) NOT NULL CHECK (btrim(name) <> ''),
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL CHECK (ends_at > starts_at),
    threshold NUMERIC(20,2) NOT NULL CHECK (threshold > 0),
    reward NUMERIC(20,2) NOT NULL CHECK (reward > 0),
    cap NUMERIC(20,2) NOT NULL CHECK (cap >= reward),
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    stopped_at TIMESTAMPTZ,
    stopped_by BIGINT REFERENCES users(id),
    CHECK ((stopped_at IS NULL) = (stopped_by IS NULL)),
    EXCLUDE USING gist (tstzrange(starts_at, ends_at, '[)') WITH &&) WHERE (stopped_at IS NULL)
);

-- An order can be fulfilled and finally refunded once. Keep even zero-reward
-- events: their principal counts towards later crossings of a threshold.
CREATE TABLE IF NOT EXISTS enterprise_recharge_reward_events (
    campaign_id BIGINT NOT NULL REFERENCES enterprise_recharge_campaigns(id),
    user_id BIGINT NOT NULL REFERENCES users(id),
    order_id BIGINT NOT NULL REFERENCES payment_orders(id),
    kind TEXT NOT NULL CHECK (kind IN ('payment','refund')),
    principal_delta NUMERIC(20,2) NOT NULL,
    reward_delta NUMERIC(20,2) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (order_id,kind),
    CHECK ((kind='payment' AND principal_delta > 0 AND reward_delta >= 0)
        OR (kind='refund' AND principal_delta < 0 AND reward_delta <= 0))
);
CREATE INDEX IF NOT EXISTS enterprise_rewards_user_idx ON enterprise_recharge_reward_events(campaign_id, user_id);
