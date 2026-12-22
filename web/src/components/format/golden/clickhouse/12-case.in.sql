select id, case when score >= 90 then 'A' when score >= 80 then 'B' else 'C' end as grade, multiIf(x = 1, 'a', x = 2, 'b', 'c') as m from results;
