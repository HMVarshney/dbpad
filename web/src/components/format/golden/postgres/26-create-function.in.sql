create or replace function add_one(x int) returns int as $$ begin return x+1; end; $$ language plpgsql;
