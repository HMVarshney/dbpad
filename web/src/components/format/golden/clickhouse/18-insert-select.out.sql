INSERT INTO archive
SELECT *
FROM events
WHERE ts < '2020-01-01';
