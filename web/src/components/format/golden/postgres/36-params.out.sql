SELECT *
FROM users
WHERE id = $1
  AND name = :name
  AND created_at > $2;
