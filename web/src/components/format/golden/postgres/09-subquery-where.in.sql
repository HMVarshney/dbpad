select id, name from users where id in (select user_id from orders where total > 100) and exists (select 1 from logins l where l.user_id = users.id);
