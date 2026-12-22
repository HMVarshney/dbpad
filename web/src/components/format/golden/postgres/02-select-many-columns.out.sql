SELECT u.id,
       u.first_name || ' ' || u.last_name AS full_name,
       u.email,
       COALESCE(u.phone, 'n/a')           AS phone,
       u.created_at::date                 AS created_day,
       COUNT(*) OVER ()                   AS total
FROM users u
WHERE u.deleted_at IS NULL
  AND u.created_at > NOW() - INTERVAL '7 days'
ORDER BY u.created_at DESC
LIMIT 50;
