ALTER TABLE "shop"."order" DROP CONSTRAINT "order_ship_to_city_check";
ALTER TABLE "shop"."order" DROP COLUMN "note";
CREATE TYPE "shop"."order_status" AS ENUM ('new', 'paid');
ALTER TABLE "shop"."order" ADD COLUMN "status" "shop"."order_status" NOT NULL;
