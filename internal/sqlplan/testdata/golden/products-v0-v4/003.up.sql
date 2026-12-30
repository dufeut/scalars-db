ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_name_check";
ALTER TABLE "catalog_product" ADD CONSTRAINT "catalog_product_name_check" CHECK ((scalars.blank_text("name") = false) AND (char_length("name") <= 40) AND (char_length("name") >= 1));
ALTER TABLE "catalog_product" DROP CONSTRAINT "catalog_product_stock_check";
ALTER TABLE "catalog_product" ADD CONSTRAINT "catalog_product_stock_check" CHECK ("stock" >= '1'::integer);
