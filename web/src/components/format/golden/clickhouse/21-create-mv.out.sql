CREATE MATERIALIZED VIEW IF NOT EXISTS db.events_daily_mv TO db.events_daily AS
SELECT toDate(ts) AS day, kind, count() AS cnt
FROM db.events
GROUP BY day, kind;
