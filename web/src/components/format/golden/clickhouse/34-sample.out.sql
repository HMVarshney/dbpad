SELECT count()
FROM events SAMPLE 0.1
WHERE ts > '2024-01-01';
