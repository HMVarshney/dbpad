create table events (id UInt64, user_id UInt64, kind LowCardinality(String), ts DateTime, payload String) engine = MergeTree order by (user_id, ts);
