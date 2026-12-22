CREATE INDEX idx_orders_user_created ON orders (user_id, created_at DESC);
