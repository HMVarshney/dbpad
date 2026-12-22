select e.id, u.name from events e any left join users u on u.id = e.user_id;
