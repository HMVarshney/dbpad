SELECT id,
       row_number() OVER (PARTITION BY user_id ORDER BY ts DESC) AS rn,
       sum(amount) OVER (PARTITION BY user_id)                   AS total
FROM events;
