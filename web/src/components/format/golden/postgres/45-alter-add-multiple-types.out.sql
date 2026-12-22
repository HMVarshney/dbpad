ALTER TABLE events
    ADD COLUMN payload            jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN source_system_name varchar(64),
    ADD COLUMN ts                 timestamptz;
