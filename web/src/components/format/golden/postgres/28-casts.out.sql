SELECT id::text, created_at::date, (price * 1.2)::numeric(10, 2), CAST(qty AS bigint), '{1,2}'::int[]
FROM items;
