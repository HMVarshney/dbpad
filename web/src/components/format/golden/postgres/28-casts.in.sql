select id::text, created_at::date, (price * 1.2)::numeric(10, 2), cast(qty as bigint), '{1,2}'::int[] from items;
