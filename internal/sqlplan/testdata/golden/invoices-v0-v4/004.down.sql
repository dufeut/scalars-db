ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__reference_key" UNIQUE ("reference");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__year__number__copy_no_key" UNIQUE ("year", "number", "copy_no");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__customer_id__reference_key" UNIQUE ("customer_id", "reference");
