SELECT t.user_id, t.cnt
FROM (SELECT user_id, COUNT(*) AS cnt FROM events WHERE kind = 'click' GROUP BY user_id) t
WHERE t.cnt > 3
ORDER BY t.cnt DESC;
