SELECT id, count()
FROM events FINAL
WHERE ts > now() - INTERVAL 1 DAY
GROUP BY id
ORDER BY id
LIMIT 5
SETTINGS
optimize_read_in_order = 1;
