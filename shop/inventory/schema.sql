-- inventory applies this every time it starts, so it must be safe to repeat.
-- "IF NOT EXISTS" never changes a table that is already there.

-- How many of each product are left.
CREATE TABLE IF NOT EXISTS stock (
	product_id text PRIMARY KEY,
	-- The queries never go below zero. If one ever did, this would stop it.
	remaining integer NOT NULL CHECK (remaining >= 0)
);

-- What is held for each order. Rows are never deleted.
CREATE TABLE IF NOT EXISTS reservations (
	order_id text PRIMARY KEY,
	-- These two are empty if the order was released before it was reserved.
	product_id text REFERENCES stock,
	quantity integer,
	released boolean NOT NULL DEFAULT false,
	CHECK (released OR (product_id IS NOT NULL AND quantity > 0))
);

-- The stock we begin with. A product that is already there keeps its count, so
-- a restart never refills it. catalog has the names and prices.
INSERT INTO stock (product_id, remaining) VALUES
	('mug', 40),
	('tshirt', 60),
	('notebook', 100),
	('poster', 25),
	('lamp', 8)
ON CONFLICT (product_id) DO NOTHING;
