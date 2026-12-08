-- +goose Up
-- Stock quantities allow three decimals, matching the form validation.
alter table products
    alter column initial_stock type numeric(12, 3)
    using initial_stock;

create table stock_counts (
    id            bigint generated always as identity primary key,
    business_date date        not null,
    waiter_names  text        not null,
    status        text        not null default 'draft'
                              check (status in ('draft', 'submitted')),
    created_by    bigint      not null references users (id),
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now(),
    submitted_by  bigint      references users (id),
    submitted_at  timestamptz,
    check (length(btrim(waiter_names)) between 1 and 200),
    -- A draft has no submission metadata; a submitted count must have both.
    check (
        (status = 'draft' and submitted_at is null and submitted_by is null)
        or
        (status = 'submitted' and submitted_at is not null and submitted_by is not null)
    )
);

-- One open draft per waiter. Creating a new count resumes the existing draft.
create unique index stock_counts_one_draft_per_user_idx
    on stock_counts (created_by)
    where status = 'draft';

create index stock_counts_submitted_at_idx
    on stock_counts (submitted_at)
    where status = 'submitted';

create table stock_count_lines (
    id             bigint generated always as identity primary key,
    count_id       bigint        not null references stock_counts (id) on delete cascade,
    product_id     bigint        not null references products (id) on delete restrict,
    inbound        numeric(12, 3) not null default 0 check (inbound >= 0),
    closing        numeric(12, 3) not null check (closing >= 0),
    -- Null while the count is a draft; filled from products at submission.
    price_per_unit numeric(12, 0) check (price_per_unit >= 0),
    created_at     timestamptz   not null default now(),
    updated_at     timestamptz   not null default now(),
    unique (count_id, product_id)
);

create index stock_count_lines_product_id_idx on stock_count_lines (product_id);

-- +goose Down
drop table stock_count_lines;
drop table stock_counts;

alter table products
    alter column initial_stock type numeric(12, 2)
    using round(initial_stock, 2);
