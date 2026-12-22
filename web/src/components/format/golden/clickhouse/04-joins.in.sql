select e.id, u.name, p.title from events e inner join users u on u.id = e.user_id left join products p on p.id = e.product_id where e.ts > '2024-01-01';
