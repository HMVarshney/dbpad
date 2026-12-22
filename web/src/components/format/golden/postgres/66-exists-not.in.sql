select * from a where not exists (select 1 from b where b.id = a.id) and a.x between 1 and 5;
