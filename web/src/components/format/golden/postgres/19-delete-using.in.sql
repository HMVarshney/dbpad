delete from orders using customers where orders.customer_id = customers.id and customers.banned = true;
