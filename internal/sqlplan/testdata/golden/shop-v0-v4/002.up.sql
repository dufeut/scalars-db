ALTER TABLE "auth"."user" RENAME TO "account";
ALTER TABLE "auth"."account" RENAME CONSTRAINT "user_pkey" TO "account_pkey";
ALTER TABLE "shop"."order" RENAME COLUMN "customer_id" TO "buyer_id";
ALTER TABLE "shop"."order" RENAME CONSTRAINT "order_customer_id_fkey" TO "order_buyer_id_fkey";
ALTER INDEX "shop"."order_customer_id_idx" RENAME TO "order_buyer_id_idx";
ALTER TABLE "shop"."order" ADD COLUMN "total" numeric(12, 2) CONSTRAINT "order_total_check" CHECK ("total" NOT IN ('NaN', 'Infinity', '-Infinity'));

-- batched, repeats until no rows change
-- $1 = "0.00"
UPDATE "shop"."order" SET "total" = $1::numeric(12, 2) WHERE ctid IN (SELECT ctid FROM "shop"."order" WHERE "total" IS NULL LIMIT 5000) RETURNING "total" IS NULL;

LOCK TABLE "shop"."order" IN ACCESS EXCLUSIVE MODE;
-- $1 = "0.00"
UPDATE "shop"."order" SET "total" = $1::numeric(12, 2) WHERE "total" IS NULL;
ALTER TABLE "shop"."order" ALTER COLUMN "total" SET NOT NULL;
