UPDATE orders
SET total  = o2.total,
    status = 'fixed'
FROM orders_fix o2
WHERE orders.id = o2.id
  AND orders.status = 'broken';
