SELECT id, name
FROM users
WHERE id IN (SELECT user_id FROM orders WHERE total > 100)
  AND EXISTS (SELECT 1 FROM logins l WHERE l.user_id = users.id);
