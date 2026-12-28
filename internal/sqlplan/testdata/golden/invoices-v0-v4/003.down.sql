ALTER TABLE "sales_invoice" DROP CONSTRAINT "sales_invoice_year_number_copy_no_key";
ALTER TABLE "sales_invoice" DROP CONSTRAINT "sales_invoice_customer_id_reference_key";
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice_year_number_key" UNIQUE ("year", "number");
ALTER TABLE "sales_invoice" DROP COLUMN "copy_no";
