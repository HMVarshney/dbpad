select u.id, o.total from users u left join lateral (select total from orders where user_id = u.id order by created_at desc limit 1) o on true;
