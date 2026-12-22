WITH recent AS (SELECT id, user_id FROM orders WHERE created_at > NOW() - INTERVAL '1 day'),
     big AS (SELECT user_id, SUM(total) AS s FROM orders GROUP BY user_id HAVING SUM(total) > 1000)
SELECT r.id, b.s
FROM recent r
         JOIN big b ON b.user_id = r.user_id;
