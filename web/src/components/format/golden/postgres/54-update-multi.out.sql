UPDATE users
SET name       = 'a',
    email      = 'b@x.com',
    updated_at = NOW()
WHERE id = 1;
