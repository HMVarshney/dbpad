ALTER TABLE example.product_keyword_tracking_stream_local
    ADD COLUMN IF NOT EXISTS rating       String AFTER input_longitude,
    ADD COLUMN IF NOT EXISTS rating_count String AFTER rating;
