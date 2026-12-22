select * from users where status in ('active', 'pending', 'invited') and role not in ('admin', 'root') and id between 5 and 10;
