select id from events prewhere kind = 'x' where ts > now() - interval 1 day;
