-- balance is still the spendable total used by every gateway and cache.
-- The bonus bucket is a subset of total funds, not an extra credit. Keep
-- historical balances unchanged: prior grants may already have been spent.
ALTER TABLE users ADD COLUMN IF NOT EXISTS bonus_balance NUMERIC(20,8) NOT NULL DEFAULT 0;

-- All usage debits, including batches and monthly-card overages, serialize
-- on the same wallet row. Only the part beyond paid funds consumes a bonus.
-- Moving money between available and frozen is not a spend.
CREATE FUNCTION wallet_cap_unspent_bonus() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.bonus_balance := LEAST(NEW.bonus_balance, GREATEST(NEW.balance + NEW.frozen_balance, 0));
    RETURN NEW;
END $$;
CREATE TRIGGER users_consume_bonus_last
    BEFORE UPDATE OF balance, frozen_balance, bonus_balance ON users
    FOR EACH ROW WHEN (NEW.bonus_balance > 0)
    EXECUTE FUNCTION wallet_cap_unspent_bonus();

ALTER TABLE users ADD CONSTRAINT users_bonus_balance_range
    CHECK (bonus_balance >= 0 AND bonus_balance <= GREATEST(balance + frozen_balance, 0)) NOT VALID;
