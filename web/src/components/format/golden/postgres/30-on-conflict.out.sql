INSERT INTO counters (key, value)
VALUES ('a', 1)
ON CONFLICT (key) DO UPDATE SET value      = counters.value + excluded.value,
                                updated_at = NOW()
RETURNING key, value;
