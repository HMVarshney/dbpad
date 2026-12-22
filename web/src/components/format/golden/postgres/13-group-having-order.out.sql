SELECT user_id, COUNT(*) AS cnt, MAX(total) AS biggest
FROM orders
WHERE status <> 'void'
GROUP BY user_id
HAVING COUNT(*) > 2
ORDER BY cnt DESC, user_id
LIMIT 10 OFFSET 20;
