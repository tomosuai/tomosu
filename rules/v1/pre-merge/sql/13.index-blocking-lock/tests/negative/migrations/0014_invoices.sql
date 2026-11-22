CREATE TABLE "public"."invoices" (id bigint PRIMARY KEY, customer_id bigint);
CREATE INDEX "invoices_customer_idx" ON "invoices" (customer_id);
CREATE UNIQUE INDEX invoices_number_key ON public.invoices (id);
