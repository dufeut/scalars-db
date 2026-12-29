ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_name_check";
ALTER TABLE "catalog_product" ADD CONSTRAINT "catalog_product_name_check" CHECK ((char_length("name") <= 200) AND (char_length("name") >= 1));
ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_stock_check";
