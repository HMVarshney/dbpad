ALTER TABLE events ON CLUSTER main
    ADD COLUMN z String,
    DROP COLUMN y;
