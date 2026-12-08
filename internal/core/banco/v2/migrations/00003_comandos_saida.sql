-- +goose Up
CREATE TABLE comandos_saida (
    chave bytea PRIMARY KEY,
    digest bytea NOT NULL,
    resultado jsonb
);

-- +goose Down
DROP TABLE comandos_saida;
