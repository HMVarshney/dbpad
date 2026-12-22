select t.user_id, t.cnt from (select user_id, count(*) as cnt from events where kind = 'click' group by user_id) t where t.cnt > 3 order by t.cnt desc;
