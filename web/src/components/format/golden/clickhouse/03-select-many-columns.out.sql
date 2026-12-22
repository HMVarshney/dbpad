SELECT toDate(ts)                   AS day,
       count()                      AS cnt,
       uniqExact(user_id)           AS users,
       sumIf(amount, status = 'ok') AS ok_amount,
       avg(duration)                AS avg_dur,
       quantile(0.95)(duration)     AS p95,
       any(country)                 AS country
FROM events
WHERE ts >= now() - INTERVAL 7 DAY
GROUP BY day
ORDER BY day DESC
LIMIT 100;
