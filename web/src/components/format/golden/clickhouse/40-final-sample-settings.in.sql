select id, count() from events final where ts > now() - interval 1 day group by id order by id limit 5 settings optimize_read_in_order = 1;
