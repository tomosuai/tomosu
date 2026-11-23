CREATE TABLE invoices (id bigint PRIMARY KEY, status text);
INSERT INTO invoices (id) SELECT id FROM orders;
UPDATE invoices SET status = 'open';
