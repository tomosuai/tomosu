ALTER TABLE "orders" ALTER COLUMN "note" SET DATA TYPE TEXT;
ALTER TABLE "orders" ALTER COLUMN "currency" SET DATA TYPE VARCHAR(10);
CREATE TABLE "invoices" (id bigint PRIMARY KEY, total integer);
ALTER TABLE "invoices" ALTER COLUMN "total" TYPE numeric(12,2);
