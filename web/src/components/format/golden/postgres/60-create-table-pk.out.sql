CREATE TABLE accounts
(
    id         uuid PRIMARY KEY        DEFAULT gen_random_uuid(),
    name       varchar(100)   NOT NULL,
    balance    numeric(12, 2) NOT NULL DEFAULT 0,
    created_at timestamptz    NOT NULL DEFAULT NOW()
);
