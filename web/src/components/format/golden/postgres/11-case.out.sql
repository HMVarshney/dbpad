SELECT id,
       CASE WHEN score >= 90 THEN 'A' WHEN score >= 80 THEN 'B' ELSE 'C' END AS grade,
       CASE status WHEN 1 THEN 'on' WHEN 2 THEN 'off' END                    AS st
FROM results;
