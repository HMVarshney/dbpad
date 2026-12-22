UPDATE users
SET active = FALSE
WHERE last_login < NOW() - INTERVAL '1 year';
