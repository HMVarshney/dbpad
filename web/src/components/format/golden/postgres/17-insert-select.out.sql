INSERT INTO archive (id, name)
SELECT id, name
FROM users
WHERE deleted_at IS NOT NULL;
