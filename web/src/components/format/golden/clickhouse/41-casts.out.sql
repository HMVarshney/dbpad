SELECT toString(id), cast(x AS UInt64), x::String, toDecimal64(price, 2)
FROM t;
