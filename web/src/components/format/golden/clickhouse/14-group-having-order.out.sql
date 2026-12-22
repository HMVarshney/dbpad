SELECT user_id, count() AS cnt
FROM events
WHERE kind != 'x'
GROUP BY user_id
HAVING cnt > 2
ORDER BY cnt DESC, user_id
LIMIT 10 OFFSET 5;
