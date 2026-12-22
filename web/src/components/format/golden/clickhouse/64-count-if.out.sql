SELECT countIf(x > 1) AS c, sumIf(y, z = 'a') AS s, uniq(u) AS u
FROM t
GROUP BY k;
