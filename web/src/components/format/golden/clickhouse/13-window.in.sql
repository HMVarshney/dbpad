select id, row_number() over (partition by user_id order by ts desc) as rn, sum(amount) over (partition by user_id) as total from events;
