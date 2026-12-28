ALTER TABLE "sales_invoice" RENAME COLUMN "reference" TO "code";
ALTER TABLE "sales_invoice" RENAME CONSTRAINT "sales_invoice_reference_key" TO "sales_invoice_code_key";
