CREATE TABLE db.t
(
    id UInt64,
    ts DateTime,
    v  Float64
) ENGINE = MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (id, ts);
