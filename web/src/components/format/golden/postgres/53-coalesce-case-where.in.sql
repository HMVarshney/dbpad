select id from t where coalesce(a, 0) > 1 and case when b = 1 then true else false end;
