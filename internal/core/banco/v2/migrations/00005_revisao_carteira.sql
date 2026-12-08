-- +goose Up
CREATE TABLE request_wallet_revisions (
    company_id text NOT NULL,
    phone_number text NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    PRIMARY KEY (company_id, phone_number)
);

ALTER TABLE request_delivery_reservations ADD COLUMN resultado text CHECK (resultado IN ('enviada', 'falha', 'incerta'));

-- +goose Down
ALTER TABLE request_delivery_reservations DROP COLUMN resultado;
DROP TABLE request_wallet_revisions;
