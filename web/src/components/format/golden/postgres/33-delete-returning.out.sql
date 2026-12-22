DELETE
FROM sessions
WHERE expires_at < NOW()
RETURNING id;
