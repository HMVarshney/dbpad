SELECT u.id, o.total
FROM users u
         LEFT JOIN LATERAL (SELECT total FROM orders WHERE user_id = u.id ORDER BY created_at DESC LIMIT 1) o ON TRUE;
