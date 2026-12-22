ALTER
TABLE
events
UPDATE status = 'done', updated = now()
WHERE id = 5;
