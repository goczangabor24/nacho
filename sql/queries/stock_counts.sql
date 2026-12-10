-- name: CreateStockCount :one
insert into stock_counts (business_date, waiter_names, created_by)
values (sqlc.arg(business_date), sqlc.arg(waiter_names), sqlc.arg(created_by))
returning id;

-- name: GetStockCount :one
select sc.id,
       sc.business_date,
       sc.waiter_names,
       sc.status,
       sc.created_by,
       sc.created_at,
       sc.updated_at,
       sc.submitted_by,
       sc.submitted_at,
       u.display_name as created_by_name,
       su.display_name as submitted_by_name
from stock_counts sc
join users u on u.id = sc.created_by
left join users su on su.id = sc.submitted_by
where sc.id = sqlc.arg(id);

-- name: GetDraftStockCountByUser :one
select id
from stock_counts
where created_by = sqlc.arg(created_by)
  and status = 'draft';

-- name: LockStockCount :one
select status
from stock_counts
where id = sqlc.arg(id)
for update;

-- name: ListStockCounts :many
select sc.id,
       sc.business_date,
       sc.waiter_names,
       sc.status,
       sc.created_by,
       sc.created_at,
       sc.submitted_by,
       sc.submitted_at,
       u.display_name as created_by_name,
       su.display_name as submitted_by_name
from stock_counts sc
join users u on u.id = sc.created_by
left join users su on su.id = sc.submitted_by
where sc.status = 'submitted'
   or sqlc.arg(see_all_drafts)::boolean
   or sc.created_by = sqlc.arg(viewer_id)
order by (sc.status = 'draft') desc, sc.submitted_at desc nulls last, sc.id desc;

-- name: UpdateStockCountDraft :exec
update stock_counts
set business_date = sqlc.arg(business_date),
    waiter_names = sqlc.arg(waiter_names),
    updated_at = now()
where id = sqlc.arg(id)
  and status = 'draft';

-- name: UpdateSubmittedStockCountHeader :exec
update stock_counts
set business_date = sqlc.arg(business_date),
    waiter_names = sqlc.arg(waiter_names),
    updated_at = now()
where id = sqlc.arg(id)
  and status = 'submitted';

-- name: UpdateStockCountLineQuantities :exec
update stock_count_lines
set inbound = sqlc.narg(inbound)::numeric,
    closing = sqlc.narg(closing)::numeric,
    updated_at = now()
where count_id = sqlc.arg(count_id)
  and product_id = sqlc.arg(product_id);

-- name: GetCorrectionNeighbourDates :one
-- Inclusive bounds: a date equal to an existing count shows up as that bound,
-- so equality is rejected by the strict comparison in Go.
select
    coalesce(max(business_date) filter (where business_date <= sqlc.arg(business_date)::date), '0001-01-01'::date)::date as previous_date,
    coalesce(min(business_date) filter (where business_date >= sqlc.arg(business_date)::date), '9999-12-31'::date)::date as next_date,
    count(*) filter (where business_date <= sqlc.arg(business_date)::date) > 0 as has_previous,
    count(*) filter (where business_date >= sqlc.arg(business_date)::date) > 0 as has_next
from stock_counts
where status = 'submitted'
  and id <> sqlc.arg(count_id);

-- name: InsertStockCountCorrection :one
insert into stock_count_corrections (count_id, corrected_by, reason, changes)
values (sqlc.arg(count_id), sqlc.arg(corrected_by), sqlc.narg(reason), sqlc.arg(changes)::jsonb)
returning id;

-- name: ListStockCountCorrections :many
select c.id,
       c.corrected_by,
       u.display_name as corrected_by_name,
       c.corrected_at,
       c.reason,
       c.changes
from stock_count_corrections c
join users u on u.id = c.corrected_by
where c.count_id = sqlc.arg(count_id)
order by c.corrected_at desc, c.id desc;

-- name: SubmitStockCount :execrows
update stock_counts
set status = 'submitted',
    submitted_by = sqlc.arg(submitted_by),
    submitted_at = now(),
    updated_at = now()
where id = sqlc.arg(id)
  and status = 'draft';

-- name: DeleteStockCountDraft :execrows
delete from stock_counts
where id = sqlc.arg(id)
  and status = 'draft';

-- name: DeleteStockCountLines :exec
delete from stock_count_lines
where count_id = sqlc.arg(count_id);

-- name: InsertStockCountLine :exec
insert into stock_count_lines (count_id, product_id, inbound, closing)
values (sqlc.arg(count_id), sqlc.arg(product_id), sqlc.arg(inbound)::numeric, sqlc.arg(closing)::numeric);

-- name: InsertUntouchedStockCountLine :exec
insert into stock_count_lines (count_id, product_id)
values (sqlc.arg(count_id), sqlc.arg(product_id));

-- name: SnapshotStockCountPrices :exec
update stock_count_lines l
set price_per_unit = p.price_per_unit,
    updated_at = now()
from products p
where p.id = l.product_id
  and l.count_id = sqlc.arg(count_id);

-- name: CountStockCountLines :one
select count(*)
from stock_count_lines
where count_id = sqlc.arg(count_id);

-- name: ListStockCountEntryProducts :many
select p.id,
       p.name,
       p.unit,
       p.active,
       p.price_per_unit,
       coalesce(prev.closing, p.initial_stock) as opening
from products p
left join lateral (
    select l.closing
    from stock_count_lines l
    join stock_counts c on c.id = l.count_id
    where l.product_id = p.id
      and l.closing is not null
      and c.status = 'submitted'
    order by c.business_date desc, c.id desc, l.id desc
    limit 1
) prev on true
where p.active
   or exists (
       select 1
       from stock_count_lines l
       where l.count_id = sqlc.arg(count_id)
         and l.product_id = p.id
   )
order by lower(p.name);

-- name: ListStockCountLines :many
with line_data as (
    select l.id,
           l.product_id,
           p.name,
           p.unit,
           l.inbound,
           l.closing,
           coalesce(l.price_per_unit, p.price_per_unit) as price_per_unit,
           (l.price_per_unit is not null)::boolean as price_frozen,
           coalesce(prev.closing, p.initial_stock) as opening
    from stock_count_lines l
    join stock_counts c on c.id = l.count_id
    join products p on p.id = l.product_id
    left join lateral (
        select l2.closing
        from stock_count_lines l2
        join stock_counts c2 on c2.id = l2.count_id
        where l2.product_id = l.product_id
          and l2.closing is not null
          and c2.status = 'submitted'
          and (
              c.submitted_at is null
              or (c2.business_date, c2.id) < (c.business_date, c.id)
          )
        order by c2.business_date desc, c2.id desc, l2.id desc
        limit 1
    ) prev on true
    where l.count_id = sqlc.arg(count_id)
),
derived as (
    select *,
           (opening + inbound - closing)::numeric as sold
    from line_data
)
select id,
       product_id,
       name,
       unit,
       coalesce(inbound::text, '')::text as inbound,
       coalesce(closing::text, '')::text as closing,
       price_per_unit,
       price_frozen,
       opening,
       coalesce(sold::text, '')::text as sold,
       coalesce((sold * price_per_unit)::text, '')::text as line_sum,
       coalesce(sold < 0, false)::boolean as negative
from derived
order by lower(name);

-- name: ListSubmittedStockCountsForExport :many
-- One row per product per submitted count, with the same derived opening,
-- sold, and line sum as the count page. All bounds are optional; when set they
-- are inclusive. Kept in step with ListStockCountLines.
with line_data as (
    select c.id as count_id,
           c.business_date,
           c.waiter_names,
           c.submitted_at,
           u.display_name as created_by_name,
           su.display_name as submitted_by_name,
           l.id as line_id,
           l.product_id,
           p.name,
           p.unit,
           l.inbound,
           l.closing,
           coalesce(l.price_per_unit, p.price_per_unit) as price_per_unit,
           coalesce(prev.closing, p.initial_stock) as opening,
           (select count(*)
            from stock_count_corrections cc
            where cc.count_id = c.id) as correction_count
    from stock_counts c
    join users u on u.id = c.created_by
    left join users su on su.id = c.submitted_by
    join stock_count_lines l on l.count_id = c.id
    join products p on p.id = l.product_id
    left join lateral (
        select l2.closing
        from stock_count_lines l2
        join stock_counts c2 on c2.id = l2.count_id
        where l2.product_id = l.product_id
          and l2.closing is not null
          and c2.status = 'submitted'
          and (c2.business_date, c2.id) < (c.business_date, c.id)
        order by c2.business_date desc, c2.id desc, l2.id desc
        limit 1
    ) prev on true
    where c.status = 'submitted'
      and (sqlc.narg(from_date)::timestamptz is null
           or c.business_date >= (sqlc.narg(from_date)::timestamptz at time zone 'UTC')::date)
      and (sqlc.narg(to_date)::timestamptz is null
           or c.business_date <= (sqlc.narg(to_date)::timestamptz at time zone 'UTC')::date)
      and (sqlc.narg(count_id)::bigint is null or c.id = sqlc.narg(count_id)::bigint)
),
derived as (
    select *,
           (opening + inbound - closing)::numeric as sold
    from line_data
)
select count_id,
       business_date,
       waiter_names,
       submitted_at,
       created_by_name,
       submitted_by_name,
       line_id,
       product_id,
       name,
       unit,
       coalesce(inbound::text, '')::text as inbound,
       coalesce(closing::text, '')::text as closing,
       price_per_unit,
       opening,
       coalesce(sold::text, '')::text as sold,
       coalesce((sold * price_per_unit)::text, '')::text as line_sum,
       coalesce((sum(sold * price_per_unit) over (partition by count_id))::text, '')::text as count_total,
       correction_count
from derived
order by business_date, count_id, lower(name);

-- name: GetLatestSubmittedStockCountDate :one
select coalesce(max(business_date), '0001-01-01'::date)::date as latest_business_date,
       count(*) > 0 as has_submitted
from stock_counts
where status = 'submitted';

-- name: LockStockCountChain :one
-- Serializes business-date checks so two waiters cannot submit an inverted
-- order at the same time. The lock is released when the transaction ends.
select 1
from (select pg_advisory_xact_lock(hashtext('nacho.stock_counts.chain'))) as lock;

-- name: ProductHasSubmittedStock :one
select exists (
    select 1
    from stock_count_lines l
    join stock_counts c on c.id = l.count_id
    where l.product_id = sqlc.arg(product_id)
      and c.status = 'submitted'
);
