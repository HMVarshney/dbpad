CREATE TABLE t
(
    id     UInt64 CODEC (Delta, ZSTD),
    name   String,
    ts     DateTime64(3, 'UTC') DEFAULT now64(),
    amount Decimal(18, 2),
    flag   UInt8 MATERIALIZED 1,
    INDEX idx_name name TYPE bloom_filter GRANULARITY 4
) ENGINE = MergeTree ORDER BY id;
