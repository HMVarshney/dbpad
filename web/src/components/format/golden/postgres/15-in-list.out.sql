SELECT *
FROM users
WHERE status IN ('active', 'pending', 'invited')
  AND role NOT IN ('admin', 'root')
  AND id BETWEEN 5 AND 10;
