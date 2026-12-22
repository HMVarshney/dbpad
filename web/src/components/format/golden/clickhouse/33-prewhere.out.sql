SELECT id
FROM events PREWHERE kind = 'x'
WHERE ts > now() - INTERVAL 1 DAY;
