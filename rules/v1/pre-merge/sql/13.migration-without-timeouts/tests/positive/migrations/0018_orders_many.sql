CREATE TABLE invoices (id bigint PRIMARY KEY);
ALTER TABLE invoices ADD COLUMN order_id bigint;
ALTER TABLE orders ADD COLUMN invoice_id bigint; -- expect-finding
ALTER TABLE orders ADD COLUMN paid_at timestamptz;
ALTER TABLE customers ADD COLUMN tier text;
