ALTER TABLE users
    ADD COLUMN nickname text,
    ADD COLUMN score    int NOT NULL DEFAULT 0,
    DROP COLUMN legacy,
    ALTER COLUMN name SET NOT NULL;
