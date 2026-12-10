-- +goose Up
-- An untouched product is part of the submitted roster, but has no measurement.
alter table stock_count_lines
    alter column inbound drop default,
    alter column inbound drop not null,
    alter column closing drop not null,
    add constraint stock_count_lines_measurement_pair
        check ((inbound is null) = (closing is null));

-- +goose Down
-- SET NOT NULL deliberately fails if a downgrade would lose historical blanks.
alter table stock_count_lines
    drop constraint stock_count_lines_measurement_pair,
    alter column inbound set not null,
    alter column inbound set default 0,
    alter column closing set not null;
