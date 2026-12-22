SELECT a.id, s.total
FROM accounts a
         JOIN (SELECT account_id, SUM(amount) AS total FROM payments GROUP BY account_id) s ON s.account_id = a.id
WHERE s.total > 0;
