create materialized view if not exists db.events_daily_mv to db.events_daily as select toDate(ts) as day, kind, count() as cnt from db.events group by day, kind;
