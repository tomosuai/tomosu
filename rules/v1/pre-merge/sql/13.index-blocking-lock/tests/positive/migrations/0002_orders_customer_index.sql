CREATE INDEX idx_orders_customer ON orders (customer_id); -- expect-finding
DROP INDEX idx_orders_legacy; -- expect-finding
