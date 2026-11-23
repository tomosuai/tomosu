ALTER TABLE orders ADD COLUMN region text NOT NULL; -- expect-finding
ALTER TABLE orders ALTER COLUMN status SET NOT NULL; -- expect-finding
