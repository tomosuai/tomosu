ALTER TABLE orders ALTER COLUMN total TYPE numeric(12,2); -- expect-finding
ALTER TABLE orders ADD COLUMN token uuid DEFAULT gen_random_uuid(); -- expect-finding
