-- name: CreateProduct :one
insert into products (name, unit, price_per_unit, initial_stock, created_by, updated_by)
values (sqlc.arg(name), sqlc.arg(unit), sqlc.arg(price_per_unit), sqlc.arg(initial_stock), sqlc.arg(actor_id), sqlc.arg(actor_id))
returning id;

-- name: GetProduct :one
select id, name, unit, price_per_unit, initial_stock, active, created_at, updated_at, created_by, updated_by
from products
where id = sqlc.arg(id);

-- name: GetProductByName :one
select id, name, unit, price_per_unit, initial_stock, active, created_at, updated_at, created_by, updated_by
from products
where lower(name) = lower(sqlc.arg(name));

-- name: ListProducts :many
select id, name, unit, price_per_unit, initial_stock, active, created_at, updated_at, created_by, updated_by
from products
order by lower(name);

-- name: UpdateProduct :exec
update products
set name = sqlc.arg(name),
    unit = sqlc.arg(unit),
    price_per_unit = sqlc.arg(price_per_unit),
    initial_stock = sqlc.arg(initial_stock),
    updated_by = sqlc.arg(actor_id),
    updated_at = now()
where id = sqlc.arg(id);

-- name: SetProductActive :exec
update products
set active = sqlc.arg(active),
    updated_by = sqlc.arg(actor_id),
    updated_at = now()
where id = sqlc.arg(id);

-- name: DeleteProduct :exec
delete from products
where id = sqlc.arg(id);
