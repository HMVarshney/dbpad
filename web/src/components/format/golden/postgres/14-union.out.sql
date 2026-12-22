SELECT id, name
FROM customers
UNION ALL
SELECT id, name
FROM suppliers
UNION
SELECT id, name
FROM partners
ORDER BY name;
