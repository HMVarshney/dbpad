SELECT a + b * c - d / 2 AS r, (a + b) * (c - d) AS q, ABS(x) % 3 AS m, a || b AS ab
FROM t
WHERE (a > 1 OR b < 2)
  AND c IS NOT NULL;
