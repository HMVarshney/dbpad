SELECT o.id, c.name, p.title, s.name AS shipper
FROM orders o
         LEFT JOIN customers c ON c.id = o.customer_id
         LEFT JOIN order_items oi ON oi.order_id = o.id AND oi.deleted = FALSE
         JOIN products p ON p.id = oi.product_id
         LEFT OUTER JOIN shippers s ON s.id = o.shipper_id
WHERE o.status = 'open';
