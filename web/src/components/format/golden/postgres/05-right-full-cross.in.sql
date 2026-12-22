select a.id, b.id from a right join b on a.id = b.a_id full join c on c.id = b.c_id cross join d;
