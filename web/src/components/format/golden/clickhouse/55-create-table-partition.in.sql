create table db.t (id UInt64, ts DateTime, v Float64) engine = MergeTree partition by toYYYYMM(ts) order by (id, ts);
