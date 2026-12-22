WITH 10 AS lim, toDate('2024-01-01') AS start_day
SELECT *
FROM events
WHERE day >= start_day
LIMIT lim;
