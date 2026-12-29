ALTER TABLE "catalog_product" RENAME COLUMN "title" TO "name";
ALTER TABLE "catalog_product" RENAME CONSTRAINT "catalog_product_title_check" TO "catalog_product_name_check";
ALTER TABLE "catalog_product" ADD COLUMN "weight" scalars.float64 CONSTRAINT "catalog_product_weight_check" CHECK (("weight" > '0'::double precision) AND ("weight" < '1000'::double precision));

-- batched, repeats until no rows change
-- $1 = 1
UPDATE "catalog_product" SET "weight" = $1::scalars.float64 WHERE ctid IN (SELECT ctid FROM "catalog_product" WHERE "weight" IS NULL LIMIT 5000) RETURNING "weight" IS NULL;

LOCK TABLE "catalog_product" IN ACCESS EXCLUSIVE MODE;
-- $1 = 1
UPDATE "catalog_product" SET "weight" = $1::scalars.float64 WHERE "weight" IS NULL;
ALTER TABLE "catalog_product" ALTER COLUMN "weight" SET NOT NULL;
