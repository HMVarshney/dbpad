CREATE TABLE IF NOT EXISTS db.events
(
    id   UInt64,
    ver  UInt32,
    name String,
    ts   DateTime DEFAULT now(),
    tags Array(String)
)
    ENGINE = ReplacingMergeTree(ver) PARTITION BY toYYYYMM(ts) ORDER BY (id, ts) TTL ts + INTERVAL 90 DAY SETTINGS index_granularity = 8192;
