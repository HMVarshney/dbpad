select user_id, count(*) as cnt, max(total) as biggest from orders where status <> 'void' group by user_id having count(*) > 2 order by cnt desc, user_id limit 10 offset 20;
