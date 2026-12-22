alter table events add column payload jsonb not null default '{}', add column source_system_name varchar(64), add column ts timestamptz;
