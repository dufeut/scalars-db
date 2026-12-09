ALTER TABLE "shop"."order" DROP COLUMN "status";
DROP TYPE "shop"."order_status";
ALTER TABLE "shop"."order" ADD COLUMN "note" scalars.text;
ALTER TABLE "shop"."order" ADD CONSTRAINT "order_ship_to_city_check" CHECK (char_length("ship_to_city") <= 100);
