-- payments applies this every time it starts, so it must be safe to repeat.
-- "IF NOT EXISTS" never changes a table that is already there.

-- Every charge we made. Rows are never deleted. The primary key makes sure that
-- no order is charged twice. A payment token is never stored.
CREATE TABLE IF NOT EXISTS charges (
	order_id text PRIMARY KEY,
	charge_id text NOT NULL UNIQUE,
	amount_cents bigint NOT NULL CHECK (amount_cents > 0)
);
