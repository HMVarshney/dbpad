select case when a > 1 then case when b > 1 then 'x' else 'y' end else 'z' end as r from t;
