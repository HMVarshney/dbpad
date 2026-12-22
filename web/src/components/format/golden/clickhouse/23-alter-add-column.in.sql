alter table example.product_keyword_tracking_stream_local add column if not exists rating String after input_longitude, add column if not exists rating_count String after rating;
