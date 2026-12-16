-- "Máquina do tempo": toda criação/alteração de produto ou usuário vira uma versão com antes e depois.
CREATE TABLE IF NOT EXISTS audit_log (
    id         BIGSERIAL PRIMARY KEY,
    entity     TEXT NOT NULL,            -- 'product' | 'user'
    entity_id  BIGINT NOT NULL,
    action     TEXT NOT NULL,            -- 'create' | 'update' | 'archive' | 'restore' | 'deactivate' | 'reactivate' | 'password' | 'snapshot'
    user_id    BIGINT REFERENCES users(id) ON DELETE RESTRICT,
    before     JSONB,
    after      JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS audit_entity ON audit_log (entity, entity_id, created_at DESC);
CREATE INDEX IF NOT EXISTS audit_time ON audit_log (created_at DESC);

CREATE OR REPLACE FUNCTION audit_actor() RETURNS BIGINT AS $$
  SELECT NULLIF(current_setting('app.user_id', true), '')::BIGINT;
$$ LANGUAGE sql STABLE;

-- Quem fez a última alteração no produto (inclusive contagem).
ALTER TABLE products ADD COLUMN IF NOT EXISTS updated_by BIGINT REFERENCES users(id) ON DELETE RESTRICT;
CREATE OR REPLACE FUNCTION products_set_updated_by() RETURNS trigger AS $$
BEGIN
  NEW.updated_by := COALESCE(audit_actor(), NEW.updated_by);
  NEW.updated_at := now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS products_updated_by ON products;
CREATE TRIGGER products_updated_by BEFORE INSERT OR UPDATE ON products FOR EACH ROW EXECUTE FUNCTION products_set_updated_by();

CREATE OR REPLACE FUNCTION audit_products() RETURNS trigger AS $$
DECLARE
  b JSONB; a JSONB; act TEXT;
BEGIN
  a := to_jsonb(NEW) - 'updated_at' - 'updated_by';
  IF TG_OP = 'INSERT' THEN
    INSERT INTO audit_log (entity, entity_id, action, user_id, before, after) VALUES ('product', NEW.id, 'create', audit_actor(), NULL, a);
    RETURN NEW;
  END IF;
  b := to_jsonb(OLD) - 'updated_at' - 'updated_by';
  -- quantidade já tem histórico próprio (movements); só registra quando muda outra coisa
  IF (b - 'quantity') = (a - 'quantity') THEN
    RETURN NEW;
  END IF;
  act := CASE
    WHEN NOT OLD.archived AND NEW.archived THEN 'archive'
    WHEN OLD.archived AND NOT NEW.archived THEN 'restore'
    ELSE 'update' END;
  INSERT INTO audit_log (entity, entity_id, action, user_id, before, after) VALUES ('product', NEW.id, act, audit_actor(), b, a);
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION audit_users() RETURNS trigger AS $$
DECLARE
  b JSONB; a JSONB; act TEXT;
BEGIN
  a := to_jsonb(NEW) - 'password_hash';
  IF TG_OP = 'INSERT' THEN
    INSERT INTO audit_log (entity, entity_id, action, user_id, before, after) VALUES ('user', NEW.id, 'create', audit_actor(), NULL, a);
    RETURN NEW;
  END IF;
  b := to_jsonb(OLD) - 'password_hash';
  act := CASE
    WHEN OLD.active AND NOT NEW.active THEN 'deactivate'
    WHEN NOT OLD.active AND NEW.active THEN 'reactivate'
    WHEN OLD.password_hash <> NEW.password_hash THEN 'password'
    WHEN b = a THEN NULL
    ELSE 'update' END;
  IF act IS NOT NULL THEN
    INSERT INTO audit_log (entity, entity_id, action, user_id, before, after) VALUES ('user', NEW.id, act, audit_actor(), b, a);
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS products_audit ON products;
CREATE TRIGGER products_audit AFTER INSERT OR UPDATE ON products FOR EACH ROW EXECUTE FUNCTION audit_products();
DROP TRIGGER IF EXISTS users_audit ON users;
CREATE TRIGGER users_audit AFTER INSERT OR UPDATE ON users FOR EACH ROW EXECUTE FUNCTION audit_users();

-- O registro de alterações também é imutável.
CREATE OR REPLACE FUNCTION audit_immutable() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'registro de alterações não pode ser alterado nem apagado';
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS audit_no_change ON audit_log;
CREATE TRIGGER audit_no_change BEFORE UPDATE OR DELETE ON audit_log FOR EACH ROW EXECUTE FUNCTION audit_immutable();

-- Ponto de partida para o que já existia antes desta versão.
INSERT INTO audit_log (entity, entity_id, action, before, after, created_at)
SELECT 'product', id, 'snapshot', NULL, to_jsonb(p) - 'updated_at' - 'updated_by', created_at FROM products p;
INSERT INTO audit_log (entity, entity_id, action, before, after, created_at)
SELECT 'user', id, 'snapshot', NULL, to_jsonb(u) - 'password_hash', created_at FROM users u;
