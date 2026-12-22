select a + b * c - d / 2 as r, (a + b) * (c - d) as q, abs(x) % 3 as m, a || b as ab from t where (a > 1 or b < 2) and c is not null;
