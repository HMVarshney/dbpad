select * from (select * from (select id from users where active) a where id > 5) b where id < 100;
