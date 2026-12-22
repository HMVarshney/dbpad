SELECT arrayMap(x -> x * 2, [1, 2, 3]) AS doubled,
       arrayFilter(x -> x > 1, arr)    AS filtered
FROM t;
