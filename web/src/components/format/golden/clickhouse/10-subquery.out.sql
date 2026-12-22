SELECT *
FROM (SELECT user_id, count() AS c FROM events GROUP BY user_id)
WHERE c > 3
ORDER BY c DESC;
