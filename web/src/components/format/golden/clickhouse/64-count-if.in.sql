select countIf(x > 1) as c, sumIf(y, z = 'a') as s, uniq(u) as u from t group by k;
