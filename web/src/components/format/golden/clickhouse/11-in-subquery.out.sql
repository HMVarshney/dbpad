SELECT *
FROM events
WHERE user_id IN (SELECT id FROM users WHERE active = 1)
  AND kind GLOBAL IN ('a', 'b');
