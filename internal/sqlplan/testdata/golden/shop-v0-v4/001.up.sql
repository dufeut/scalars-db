CREATE TABLE "auth_user" (
  "id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "auth_user_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "auth_user" ADD COLUMN "email" scalars.email NOT NULL;
CREATE TABLE "shop_order" (
  "id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "shop_order_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "shop_order" ADD COLUMN "customer_id" scalars.uuid_v7 NOT NULL;
ALTER TABLE "shop_order" ADD CONSTRAINT "shop_order_customer_id_fkey" FOREIGN KEY ("customer_id") REFERENCES "auth_user" ("id") ON DELETE NO ACTION;
CREATE INDEX "shop_order_customer_id_idx" ON "shop_order" ("customer_id");
ALTER TABLE "shop_order" ADD COLUMN "ship_to" jsonb NOT NULL CONSTRAINT "shop_order_ship_to_check" CHECK (jsonb_typeof("ship_to") = 'object');
CREATE TYPE "shop_order_status" AS ENUM ('new', 'paid');
ALTER TABLE "shop_order" ADD COLUMN "status" "shop_order_status" NOT NULL;
CREATE SCHEMA IF NOT EXISTS "auth";
CREATE SCHEMA IF NOT EXISTS "shop";
ALTER TABLE "auth_user" SET SCHEMA "auth";
ALTER TABLE "shop_order" SET SCHEMA "shop";
ALTER TABLE "auth"."auth_user" RENAME TO "user";
ALTER TABLE "shop"."shop_order" RENAME TO "order";
ALTER TABLE "auth"."user" RENAME CONSTRAINT "auth_user_pkey" TO "user_pkey";
ALTER TABLE "shop"."order" RENAME CONSTRAINT "shop_order_pkey" TO "order_pkey";
ALTER TABLE "shop"."order" RENAME CONSTRAINT "shop_order_ship_to_check" TO "order_ship_to_check";
ALTER TABLE "shop"."order" RENAME CONSTRAINT "shop_order_customer_id_fkey" TO "order_customer_id_fkey";
ALTER INDEX "shop"."shop_order_customer_id_idx" RENAME TO "order_customer_id_idx";
ALTER TYPE "shop_order_status" SET SCHEMA "shop";
ALTER TYPE "shop"."shop_order_status" RENAME TO "order_status";
ALTER TABLE "shop"."order" ADD COLUMN "ship_to_street" scalars.string;
ALTER TABLE "shop"."order" ADD COLUMN "ship_to_city" scalars.string;
UPDATE "shop"."order" SET "ship_to_street" = ("ship_to" #>> '{street}'::text[])::scalars.string, "ship_to_city" = ("ship_to" #>> '{city}'::text[])::scalars.string;
ALTER TABLE "shop"."order" ALTER COLUMN "ship_to_street" SET NOT NULL;
ALTER TABLE "shop"."order" ALTER COLUMN "ship_to_city" SET NOT NULL;
ALTER TABLE "shop"."order" DROP COLUMN "ship_to";
ALTER TABLE "shop"."order" DROP CONSTRAINT "order_customer_id_fkey";
ALTER TABLE "shop"."order" ADD CONSTRAINT "order_customer_id_fkey" FOREIGN KEY ("customer_id") REFERENCES "auth"."user" ("id") ON DELETE CASCADE;
