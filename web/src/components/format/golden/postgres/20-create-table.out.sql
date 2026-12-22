CREATE TABLE users
(
    id         bigserial PRIMARY KEY,
    name       text                NOT NULL,
    email      varchar(255) UNIQUE NOT NULL,
    age        int                          DEFAULT 0,
    created_at timestamptz         NOT NULL DEFAULT NOW(),
    CONSTRAINT age_check CHECK (age >= 0)
);
