SELECT id,
       ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at DESC) AS rn,
       SUM(total) OVER (PARTITION BY user_id)                            AS user_total,
       LAG(total) OVER w                                                 AS prev_total
FROM orders
WINDOW w AS (ORDER BY created_at);
