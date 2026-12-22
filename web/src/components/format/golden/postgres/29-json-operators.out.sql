SELECT data -> 'a' ->> 'b' AS b, data #> '{x,y}' AS xy, data @> '{"k":1}' AS has_k, data ->> 'name'
FROM docs
WHERE data ? 'name';
