WITH recent AS (SELECT id, user_id FROM events WHERE ts > now() - INTERVAL 1 DAY),
     big AS (SELECT user_id, sum(amount) AS s FROM events GROUP BY user_id)
SELECT r.id, b.s
FROM recent r
         JOIN big b ON b.user_id = r.user_id;
