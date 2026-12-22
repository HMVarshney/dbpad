with (select max(a) from t) as m select a from t where a = m;
