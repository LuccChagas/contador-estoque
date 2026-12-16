-- Nada que tenha histórico é apagado de verdade: produtos e usuários são só desativados.
ALTER TABLE products ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
ALTER TABLE products ADD COLUMN IF NOT EXISTS archived_by BIGINT REFERENCES users(id);
ALTER TABLE users ADD COLUMN IF NOT EXISTS active BOOLEAN NOT NULL DEFAULT TRUE;

-- Impede DELETE físico que apagaria ou desligaria movimentos do histórico.
ALTER TABLE movements DROP CONSTRAINT IF EXISTS movements_product_id_fkey;
ALTER TABLE movements ADD CONSTRAINT movements_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE RESTRICT;
ALTER TABLE movements DROP CONSTRAINT IF EXISTS movements_user_id_fkey;
ALTER TABLE movements ADD CONSTRAINT movements_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT;

-- Movimentos são imutáveis: bloqueia UPDATE e DELETE na tabela de histórico.
CREATE OR REPLACE FUNCTION movements_immutable() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'histórico de movimentos não pode ser alterado nem apagado';
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS movements_no_change ON movements;
CREATE TRIGGER movements_no_change BEFORE UPDATE OR DELETE ON movements
  FOR EACH ROW EXECUTE FUNCTION movements_immutable();
