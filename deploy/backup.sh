#!/bin/sh
# Backup do banco do estoque. Roda no serviço estoque-backup (docker-compose.prod.yml).
#   sem argumento: fica em loop e faz um backup por dia, a partir das 03:30
#   "agora":       faz um backup na hora e sai (use antes de cada atualização)
set -eu
umask 077
DIR=/backups
DIAS=30

dump() {
  final="$DIR/$1.sql.gz"
  tmp="$DIR/.$1.tmp"
  # arquivo temporário + mv: um dump que falhou nunca fica com nome de backup bom
  pg_dump --clean --if-exists > "$tmp" && gzip -f "$tmp" && mv "$tmp.gz" "$final" || {
    rm -f "$tmp" "$tmp.gz"; echo "$(date) ERRO no backup $1"; return 1; }
  echo "$(date) backup criado: $final"
}

if [ "${1:-}" = "agora" ]; then
  dump "manual-$(date +%F-%H%M%S)"
  exit
fi

while true; do
  hoje=$(date +%F)
  if [ "$(date +%H%M)" -ge 330 ] && [ ! -f "$DIR/diario-$hoje.sql.gz" ]; then
    if dump "diario-$hoje"; then
      find "$DIR" -name 'diario-*.sql.gz' -mtime +$DIAS -delete
    fi
  fi
  sleep 300
done
