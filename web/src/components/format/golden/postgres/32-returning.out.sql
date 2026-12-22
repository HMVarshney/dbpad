UPDATE users
SET name = 'x'
WHERE id = 5
RETURNING id, name;
