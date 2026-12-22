select * from events where user_id in (select id from users where active = 1) and kind global in ('a', 'b');
