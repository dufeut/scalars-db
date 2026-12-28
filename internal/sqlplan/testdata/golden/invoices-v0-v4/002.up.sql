ALTER TABLE "sales_invoice" RENAME COLUMN "code" TO "reference";
ALTER TABLE "sales_invoice" RENAME CONSTRAINT "sales_invoice_code_key" TO "sales_invoice_reference_key";
