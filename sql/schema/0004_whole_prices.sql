-- +goose Up
-- Prices are whole currency units; the restaurant does not use decimals.
-- Existing values are rounded once during this conversion.
alter table products
    alter column price_per_unit type numeric(12, 0)
    using round(price_per_unit);

-- +goose Down
alter table products
    alter column price_per_unit type numeric(12, 2)
    using price_per_unit;
