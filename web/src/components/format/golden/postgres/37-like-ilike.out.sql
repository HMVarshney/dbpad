SELECT *
FROM users
WHERE name ILIKE '%bob%'
   OR email LIKE '%@x.com'
   OR name SIMILAR TO 'a%';
