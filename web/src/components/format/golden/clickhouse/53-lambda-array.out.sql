SELECT arrayFilter(x -> x > 1, arr) AS f
FROM t
WHERE has(arr, 1);
