ALTER TABLE "sales_invoice" RENAME COLUMN "code" TO "reference";
ALTER TABLE "sales_invoice" RENAME CONSTRAINT "sales_invoice__code_key" TO "sales_invoice__reference_key";
