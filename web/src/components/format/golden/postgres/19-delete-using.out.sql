DELETE
FROM orders USING customers
WHERE orders.customer_id = customers.id
  AND customers.banned = TRUE;
