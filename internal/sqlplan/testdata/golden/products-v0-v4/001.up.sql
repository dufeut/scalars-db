CREATE TABLE "catalog_product" (
  "id" scalars.uuid_v7 NOT NULL,
  "title" scalars.string NOT NULL CONSTRAINT "catalog_product_title_check" CHECK ((char_length("title") <= 80) AND (char_length("title") >= 1)),
  "price" numeric(10, 2) NOT NULL CONSTRAINT "catalog_product_price_check" CHECK (("price" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("price" > '0'::numeric) AND ("price" <= '9999.99'::numeric)),
  "stock" scalars.int32 NOT NULL CONSTRAINT "catalog_product_stock_check" CHECK ("stock" >= '0'::integer),
  "tags" jsonb NOT NULL CONSTRAINT "catalog_product_tags_check" CHECK (CASE WHEN jsonb_typeof("tags") <> 'array' THEN false ELSE jsonb_array_length("tags") <= 10 END),
  "extra" scalars.object NOT NULL CONSTRAINT "catalog_product_extra_check" CHECK (scalars.count_keys("extra") <= 20),
  CONSTRAINT "catalog_product_pkey" PRIMARY KEY ("id")
);
CREATE TABLE "catalog_offer" (
  "id" scalars.uuid_v7 NOT NULL,
  "price" numeric(10, 2) NOT NULL CONSTRAINT "catalog_offer_price_check" CHECK (("price" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("price" > '0'::numeric) AND ("price" <= '100'::numeric)),
  CONSTRAINT "catalog_offer_pkey" PRIMARY KEY ("id")
);
