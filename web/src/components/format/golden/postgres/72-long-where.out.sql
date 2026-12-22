SELECT id
FROM orders
WHERE status = 'open'
  AND customer_id IN (SELECT id FROM customers WHERE region = 'EU' AND tier = 'gold')
  AND created_at > NOW() - INTERVAL '30 days'
  AND total > 100
ORDER BY created_at DESC;
