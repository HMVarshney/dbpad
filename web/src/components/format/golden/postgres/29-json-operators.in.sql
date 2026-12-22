select data->'a'->>'b' as b, data #> '{x,y}' as xy, data @> '{"k":1}' as has_k, data ->> 'name' from docs where data ? 'name';
