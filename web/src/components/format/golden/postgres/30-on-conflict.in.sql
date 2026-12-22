insert into counters (key, value) values ('a', 1) on conflict (key) do update set value = counters.value + excluded.value, updated_at = now() returning key, value;
