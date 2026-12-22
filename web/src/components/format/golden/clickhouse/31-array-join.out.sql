SELECT id, tag
FROM events
         ARRAY JOIN tags AS tag
WHERE tag != '';
