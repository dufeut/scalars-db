CREATE TABLE "sales_customer" (
  "id" scalars.uuid_v7 NOT NULL,
  "email" scalars.email NOT NULL,
  CONSTRAINT "sales_customer_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "sales_customer" ADD CONSTRAINT "sales_customer__email_key" UNIQUE ("email");
CREATE TABLE "sales_invoice" (
  "id" scalars.uuid_v7 NOT NULL,
  "code" scalars.string NOT NULL,
  "year" scalars.int32 NOT NULL,
  "number" scalars.int32 NOT NULL,
  "customer_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "sales_invoice_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice_customer_id_fkey" FOREIGN KEY ("customer_id") REFERENCES "sales_customer" ("id") ON DELETE NO ACTION;
CREATE INDEX "sales_invoice_customer_id_idx" ON "sales_invoice" ("customer_id");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__code_key" UNIQUE ("code");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__year__number_key" UNIQUE ("year", "number");
