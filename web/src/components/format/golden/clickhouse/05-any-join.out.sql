SELECT e.id, u.name
FROM events e ANY
         LEFT JOIN users u ON u.id = e.user_id;
