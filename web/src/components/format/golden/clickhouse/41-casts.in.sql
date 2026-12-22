select toString(id), cast(x as UInt64), x::String, toDecimal64(price, 2) from t;
