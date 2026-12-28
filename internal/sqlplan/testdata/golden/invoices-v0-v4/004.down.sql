ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice_reference_key" UNIQUE ("reference");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice_year_number_copy_no_key" UNIQUE ("year", "number", "copy_no");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice_customer_id_reference_key" UNIQUE ("customer_id", "reference");
