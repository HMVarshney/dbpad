select a.id, s.total from accounts a join (select account_id, sum(amount) as total from payments group by account_id) s on s.account_id = a.id where s.total > 0;
