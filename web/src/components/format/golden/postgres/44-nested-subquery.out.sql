SELECT *
FROM (SELECT * FROM (SELECT id FROM users WHERE active) a WHERE id > 5) b
WHERE id < 100;
