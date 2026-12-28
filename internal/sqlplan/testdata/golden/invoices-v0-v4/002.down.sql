ALTER TABLE "sales_invoice" RENAME COLUMN "reference" TO "code";
ALTER TABLE "sales_invoice" RENAME CONSTRAINT "sales_invoice__reference_key" TO "sales_invoice__code_key";
