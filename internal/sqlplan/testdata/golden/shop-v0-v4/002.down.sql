ALTER TABLE "shop"."order" DROP COLUMN "total";
ALTER TABLE "shop"."order" RENAME COLUMN "buyer_id" TO "customer_id";
ALTER TABLE "shop"."order" RENAME CONSTRAINT "order_buyer_id_fkey" TO "order_customer_id_fkey";
ALTER INDEX "shop"."order_buyer_id_idx" RENAME TO "order_customer_id_idx";
ALTER TABLE "auth"."account" RENAME TO "user";
ALTER TABLE "auth"."user" RENAME CONSTRAINT "account_pkey" TO "user_pkey";
