SELECT *
FROM orders
         JOIN customers USING (customer_id)
WHERE orders.total > 5;
