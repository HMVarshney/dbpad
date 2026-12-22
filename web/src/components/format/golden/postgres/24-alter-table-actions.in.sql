alter table users add column nickname text, add column score int not null default 0, drop column legacy, alter column name set not null;
