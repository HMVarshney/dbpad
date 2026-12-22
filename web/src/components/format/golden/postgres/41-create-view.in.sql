create or replace view active_users as select id, name from users where active = true;
