update orders set total = o2.total, status = 'fixed' from orders_fix o2 where orders.id = o2.id and orders.status = 'broken';
