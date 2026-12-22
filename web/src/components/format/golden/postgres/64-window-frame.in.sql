select a, sum(b) over (partition by c order by d rows between unbounded preceding and current row) as running from t;
