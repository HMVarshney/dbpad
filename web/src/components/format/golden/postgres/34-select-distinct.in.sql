select distinct on (user_id) user_id, created_at, total from orders order by user_id, created_at desc;
