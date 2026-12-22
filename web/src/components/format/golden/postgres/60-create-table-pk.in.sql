create table accounts (id uuid primary key default gen_random_uuid(), name varchar(100) not null, balance numeric(12, 2) not null default 0, created_at timestamptz not null default now());
