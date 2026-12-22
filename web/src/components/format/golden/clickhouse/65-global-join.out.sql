SELECT *
FROM dist_t AS d GLOBAL
         INNER JOIN local_t AS l ON d.id = l.id;
