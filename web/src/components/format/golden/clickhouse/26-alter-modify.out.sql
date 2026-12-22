ALTER TABLE events
    MODIFY COLUMN name String,
    MODIFY COLUMN ts   DateTime64(3) DEFAULT now();
