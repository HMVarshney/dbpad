ALTER TABLE events
    ADD COLUMN c    Int32 AFTER b,
    DROP COLUMN a,
    MODIFY COLUMN d String,
    COMMENT COLUMN d 'note';
