-- +goose Up
CREATE TABLE request_delivery_reservations (
    protocol text NOT NULL REFERENCES requests(protocol) ON DELETE CASCADE,
    delivery_key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (protocol, delivery_key)
);

-- +goose Down
DROP TABLE request_delivery_reservations;
