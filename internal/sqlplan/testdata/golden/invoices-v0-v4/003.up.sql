ALTER TABLE "sales_invoice" ADD COLUMN "copy_no" scalars.int32;

-- batched, repeats until no rows change
-- $1 = 1
UPDATE "sales_invoice" SET "copy_no" = $1::scalars.int32 WHERE ctid IN (SELECT ctid FROM "sales_invoice" WHERE "copy_no" IS NULL LIMIT 5000) RETURNING "copy_no" IS NULL;

LOCK TABLE "sales_invoice" IN ACCESS EXCLUSIVE MODE;
-- $1 = 1
UPDATE "sales_invoice" SET "copy_no" = $1::scalars.int32 WHERE "copy_no" IS NULL;
ALTER TABLE "sales_invoice" ALTER COLUMN "copy_no" SET NOT NULL;
ALTER TABLE "sales_invoice" DROP CONSTRAINT "sales_invoice__year__number_key";
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__year__number__copy_no_key" UNIQUE ("year", "number", "copy_no");
ALTER TABLE "sales_invoice" ADD CONSTRAINT "sales_invoice__customer_id__reference_key" UNIQUE ("customer_id", "reference");
