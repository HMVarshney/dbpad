SELECT id,
       CASE WHEN score >= 90 THEN 'A' WHEN score >= 80 THEN 'B' ELSE 'C' END AS grade,
       multiIf(x = 1, 'a', x = 2, 'b', 'c')                                  AS m
FROM results;
