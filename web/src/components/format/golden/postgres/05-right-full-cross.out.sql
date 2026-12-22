SELECT a.id, b.id
FROM a
         RIGHT JOIN b ON a.id = b.a_id
         FULL JOIN c ON c.id = b.c_id
         CROSS JOIN d;
