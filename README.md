# Contador de Estoque

App web interno para contar estoque (ex.: gelo 5kg, 3kg), feito para usar no celular e no PC.
Instala no iPhone como app (atalho na Tela de Início) e funciona em tela cheia.

- **Backend:** Go (net/http), JWT (HS256), bcrypt, PostgreSQL (pgx)
- **Frontend:** HTML/CSS/JS puro, PWA, tema escuro, responsivo (barra inferior no celular, menu lateral no PC)
- **Infra local:** Docker Compose (app + Postgres)

## Rodar local

```bash
cp .env.example .env
# edite JWT_SECRET (openssl rand -hex 32) e ADMIN_PASSWORD
docker compose up -d --build
```

Abra http://localhost:8080 e entre com `ADMIN_USER` / `ADMIN_PASSWORD`.
O administrador é criado só na primeira subida (banco vazio). Depois, crie a equipe em **Configurações → Equipe**.

Para testar no celular na mesma rede: `http://IP-DO-PC:8080`.
O atalho no iPhone com tela cheia e service worker exige HTTPS, então teste a instalação já no domínio.

### Rodar sem Docker (desenvolvimento)

```bash
docker compose up -d db
cd backend
JWT_SECRET=$(openssl rand -hex 32) ADMIN_PASSWORD=senha-local-123 \
DATABASE_URL=postgres://estoque:estoque@localhost:5432/estoque?sslmode=disable \
go run .
```

(para isso, exponha a porta 5432 do serviço `db` no compose)

## Funcionalidades

- **Início:** abas por produto, número grande, botões − e +, lançar quantidade (entrada/saída com observação), ajustar contagem, zerar. Deslize para trocar de produto.
- **Todos:** todos os produtos com − e +; o número fica amarelo quando está abaixo do alerta mínimo.
- **Novo produto (+ central):** nome, unidade, quantidade por toque, alerta de estoque baixo e estoque inicial.
- **Histórico:** filtro por período (hoje, ontem, 7 dias, 30 dias, mês, tudo ou datas), por produto e agrupamento:
  - *Automático:* toques seguidos do mesmo usuário (até 10 min entre eles) viram um lançamento só, ex. “Entrada +12 · 85 → 97”.
  - *Por hora, dia, semana ou mês:* soma entradas, saídas e ajustes de cada produto no período.
  - *Cada toque:* lista bruta.
  - Resumo do período por produto: entradas, saídas, ajustes, saldo e estoque inicial → final.
- **Configurações:** alterar senha, vibração, manter tela ativa, instruções de instalação, gestão de usuários (admin).
- Estoque nunca fica negativo; cada movimento guarda quem fez e quando. Remover um produto só o arquiva (histórico fica).

## API

Todas as rotas (menos login e health) exigem `Authorization: Bearer <token>`.

| Método | Rota | Descrição |
|---|---|---|
| POST | `/api/auth/login` | `{username, password}` → `{token, user}` (token vale 30 dias) |
| GET | `/api/me` | usuário logado |
| PUT | `/api/me/password` | `{current, new}` |
| GET/POST | `/api/products` | listar / criar `{name, unit, step, min_alert, quantity}` |
| PUT/DELETE | `/api/products/{id}` | editar / arquivar |
| POST | `/api/products/{id}/move` | `{kind: in\|out\|set\|reset, amount, note}` |
| POST | `/api/products/reorder` | `{ids: [...]}` |
| GET | `/api/history` | `from`, `to` (AAAA-MM-DD), `products` (ids separados por vírgula), `group` (auto, hour, day, week, month, none) |
| GET/POST | `/api/users` | admin: listar / criar |
| PUT | `/api/users/{id}/password` | admin: redefinir senha |
| DELETE | `/api/users/{id}` | admin: remover |

## Identidade visual

As cores ficam no topo de `web/app.css` (`--brand`, `--accent`, ...). Troque ali para aplicar o guia da marca.

## Deploy (devservice.com.br)

A imagem é única (Go serve a API e o frontend). Em Coolify/Traefik: aponte o subdomínio para a porta 8080 do serviço `app`,
defina `JWT_SECRET`, `ADMIN_PASSWORD` e `POSTGRES_PASSWORD` fortes e mantenha HTTPS (necessário para o PWA no iPhone).
