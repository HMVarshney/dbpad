select * from users where id = $1 and name = :name and created_at > $2;
