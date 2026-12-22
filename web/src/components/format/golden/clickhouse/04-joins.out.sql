SELECT e.id, u.name, p.title
FROM events e
         INNER JOIN users u ON u.id = e.user_id
         LEFT JOIN products p ON p.id = e.product_id
WHERE e.ts > '2024-01-01';
