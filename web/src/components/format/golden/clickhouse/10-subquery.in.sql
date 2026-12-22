select * from (select user_id, count() as c from events group by user_id) where c > 3 order by c desc;
