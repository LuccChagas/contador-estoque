-- Usuário precisa trocar a senha no próximo login (primeiro acesso ou senha redefinida pelo admin).
ALTER TABLE users ADD COLUMN IF NOT EXISTS must_change_password BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE users SET must_change_password = TRUE;
