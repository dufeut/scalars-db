ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_stock_check";
ALTER TABLE "catalog_product" ADD CONSTRAINT "catalog_product_stock_check" CHECK ("stock" >= '0'::integer);
ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_name_check";
ALTER TABLE "catalog_product" ADD CONSTRAINT "catalog_product_name_check" CHECK ((char_length("name") <= 80) AND (char_length("name") >= 1));
