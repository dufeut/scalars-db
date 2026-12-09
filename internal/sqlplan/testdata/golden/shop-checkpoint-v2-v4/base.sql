CREATE SCHEMA IF NOT EXISTS "auth";
CREATE SCHEMA IF NOT EXISTS "shop";
CREATE TYPE "shop"."order_status" AS ENUM ('new', 'paid');
CREATE TABLE "auth"."account" (
  "id" scalars.uuid_v7 NOT NULL,
  "email" scalars.email NOT NULL,
  CONSTRAINT "account_pkey" PRIMARY KEY ("id")
);
CREATE TABLE "shop"."order" (
  "id" scalars.uuid_v7 NOT NULL,
  "buyer_id" scalars.uuid_v7 NOT NULL,
  "ship_to_street" scalars.string NOT NULL,
  "ship_to_city" scalars.string NOT NULL,
  "status" "shop"."order_status" NOT NULL,
  "total" numeric(12, 2) NOT NULL CONSTRAINT "order_total_check" CHECK ("total" NOT IN ('NaN', 'Infinity', '-Infinity')),
  CONSTRAINT "order_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "shop"."order" ADD CONSTRAINT "order_buyer_id_fkey" FOREIGN KEY ("buyer_id") REFERENCES "auth"."account" ("id") ON DELETE CASCADE;
CREATE INDEX "order_buyer_id_idx" ON "shop"."order" ("buyer_id");
