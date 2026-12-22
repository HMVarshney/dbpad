WITH (SELECT max(a) FROM t) AS m
SELECT a
FROM t
WHERE a = m;
