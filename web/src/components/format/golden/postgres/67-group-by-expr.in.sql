select date_trunc('day', created_at) as day, count(*) as n from events group by 1 order by 1 desc;
