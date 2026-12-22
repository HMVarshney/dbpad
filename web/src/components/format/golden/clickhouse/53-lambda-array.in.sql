select arrayFilter(x -> x > 1, arr) as f from t where has(arr, 1);
