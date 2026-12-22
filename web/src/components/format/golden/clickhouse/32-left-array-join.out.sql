SELECT id, tag
FROM events
         LEFT ARRAY JOIN tags AS tag;
