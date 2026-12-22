select a, count(*) from t group by a having count(*) > 1 and sum(b) < 10;
