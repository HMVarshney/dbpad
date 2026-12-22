create function f() returns trigger as $body$
begin
  new.updated_at := now();
  return new;
end;
$body$ language plpgsql;
