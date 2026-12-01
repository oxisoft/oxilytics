-- +goose Up
-- Products left without any app (all listings unlinked before 1.0.18 started
-- deleting them on the last unlink) are removed once. Metrics belong to apps,
-- so no data is lost. Archived products are kept: archiving is a deliberate act.
DELETE FROM products
WHERE archived = 0
  AND NOT EXISTS (SELECT 1 FROM apps WHERE apps.product_id = products.id);

-- +goose Down
SELECT 1;
