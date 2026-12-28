ALTER TABLE "sales_invoice" DROP CONSTRAINT "sales_invoice__year__number__copy_no_key";
ALTER TABLE "sales_invoice" DROP CONSTRAINT "sales_invoice__customer_id__reference_key";
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__year__number_key" UNIQUE ("year", "number");
ALTER TABLE "sales_invoice" DROP COLUMN "copy_no";
