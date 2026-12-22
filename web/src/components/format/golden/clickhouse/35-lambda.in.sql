select arrayMap(x -> x * 2, [1, 2, 3]) as doubled, arrayFilter(x -> x > 1, arr) as filtered from t;
