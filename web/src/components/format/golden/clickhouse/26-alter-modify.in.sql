alter table events modify column name String, modify column ts DateTime64(3) default now();
