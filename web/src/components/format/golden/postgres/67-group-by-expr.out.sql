SELECT DATE_TRUNC('day', created_at) AS day, COUNT(*) AS n
FROM events
GROUP BY 1
ORDER BY 1 DESC;
