ALTER TABLE "catalog_product" DROP COLUMN "weight";
ALTER TABLE "catalog_product" RENAME COLUMN "name" TO "title";
ALTER TABLE "catalog_product" RENAME CONSTRAINT "catalog_product_name_check" TO "catalog_product_title_check";
