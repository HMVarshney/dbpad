select user_id, count() as cnt from events where kind != 'x' group by user_id having cnt > 2 order by cnt desc, user_id limit 10 offset 5;
