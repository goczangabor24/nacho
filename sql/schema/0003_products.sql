-- +goose Up
create table products (
    id             bigint generated always as identity primary key,
    name           text          not null,
    unit           text          not null check (unit in ('piece', 'liter')),
    price_per_unit numeric(12, 2) not null check (price_per_unit >= 0),
    initial_stock  numeric(12, 2) not null default 0 check (initial_stock >= 0),
    active         boolean       not null default true,
    created_at     timestamptz   not null default now(),
    updated_at     timestamptz   not null default now(),
    created_by     bigint        references users (id),
    updated_by     bigint        references users (id),
    -- Pieces are whole things; liters may be fractional.
    check (unit <> 'piece' or initial_stock = trunc(initial_stock))
);

-- Product names are unique regardless of case, matching the login lookup
-- style used for usernames.
create unique index products_name_lower_idx on products (lower(name));

-- +goose Down
drop table products;
