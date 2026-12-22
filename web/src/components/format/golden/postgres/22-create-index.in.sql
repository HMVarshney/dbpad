create unique index concurrently if not exists idx_users_email on users using btree (lower(email)) where deleted_at is null;
