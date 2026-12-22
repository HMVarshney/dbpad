CREATE TABLE orders
(
    id      bigserial PRIMARY KEY,
    user_id bigint         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    total   numeric(10, 2) NOT NULL DEFAULT 0,
    status  text           NOT NULL DEFAULT 'open',
    PRIMARY KEY (id),
    FOREIGN KEY (user_id) REFERENCES users (id)
);
