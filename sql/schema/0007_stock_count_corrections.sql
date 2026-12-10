-- +goose Up
-- Append-only log of changes to submitted counts. Rows are never updated or
-- deleted; correcting a correction adds another row.
create table stock_count_corrections (
    id           bigint generated always as identity primary key,
    count_id     bigint      not null references stock_counts (id) on delete restrict,
    corrected_by bigint      not null references users (id),
    corrected_at timestamptz not null default now(),
    reason       text,
    changes      jsonb       not null,
    check (reason is null or length(btrim(reason)) between 1 and 500)
);

create index stock_count_corrections_count_id_idx
    on stock_count_corrections (count_id, corrected_at desc);

-- +goose Down
drop table stock_count_corrections;
