select * from orders join customers using (customer_id) where orders.total > 5;
