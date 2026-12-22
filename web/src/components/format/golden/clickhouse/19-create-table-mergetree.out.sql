CREATE TABLE events
(
    id      UInt64,
    user_id UInt64,
    kind    LowCardinality(String),
    ts      DateTime,
    payload String
) ENGINE = MergeTree ORDER BY (user_id, ts);
