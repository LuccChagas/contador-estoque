-- MCP: outros sistemas usam o estoque com uma chave própria, e pessoas conectam o Claude com o login delas (OAuth).

-- Cada integração é um usuário de serviço: assim todo movimento e alteração sai com o nome do sistema no histórico.
ALTER TABLE users ADD COLUMN IF NOT EXISTS is_service BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE api_keys (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    name         TEXT NOT NULL,
    level        TEXT NOT NULL CHECK (level IN ('leitura','operacao','admin')),
    key_hash     TEXT NOT NULL UNIQUE,      -- SHA-256; a chave em si nunca é guardada
    key_hint     TEXT NOT NULL,             -- últimos caracteres, para reconhecer a chave
    created_by   BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);

-- Referência externa (ex.: número do pedido): repetir a mesma chamada não movimenta o estoque duas vezes.
CREATE TABLE mcp_requests (
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    ref        TEXT NOT NULL,
    args_hash  TEXT NOT NULL,
    result     JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, ref)
);

CREATE TABLE oauth_clients (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    redirect_uris TEXT[] NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE oauth_codes (
    code_hash      TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id        BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    level          TEXT NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL
);

CREATE TABLE oauth_grants (
    id                BIGSERIAL PRIMARY KEY,
    client_id         TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE RESTRICT,
    user_id           BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    level             TEXT NOT NULL CHECK (level IN ('leitura','operacao','admin')),
    access_hash       TEXT NOT NULL UNIQUE,
    access_expires_at TIMESTAMPTZ NOT NULL,
    refresh_hash      TEXT NOT NULL UNIQUE,
    refresh_expires_at TIMESTAMPTZ NOT NULL,
    prev_refresh_hash TEXT,
    rotated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at      TIMESTAMPTZ,
    revoked_at        TIMESTAMPTZ
);
CREATE INDEX oauth_grants_prev ON oauth_grants (prev_refresh_hash);

-- Trocar a senha ou desativar a pessoa derruba os aplicativos que ela conectou.
CREATE FUNCTION revoke_user_grants() RETURNS trigger AS $$
BEGIN
  IF OLD.password_hash <> NEW.password_hash OR (OLD.active AND NOT NEW.active) THEN
    UPDATE oauth_grants SET revoked_at = now() WHERE user_id = NEW.id AND revoked_at IS NULL;
    DELETE FROM oauth_codes WHERE user_id = NEW.id;
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER users_revoke_grants AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION revoke_user_grants();
