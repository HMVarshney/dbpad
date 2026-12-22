SELECT user_id, ts
FROM events
ORDER BY ts DESC
LIMIT 3 BY user_id;
