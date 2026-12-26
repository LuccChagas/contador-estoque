# Contador de Estoque · Refrigério Distribuidora

App web interno para a equipe contar o estoque (gelo 5 kg, 3 kg, açaí, etc.) pelo celular ou pelo PC.
No iPhone ele vira um "app" na Tela de Início, abre em tela cheia e não tem anúncio nem tela de pagamento.

![stack](https://img.shields.io/badge/Go-1.26-00ADD8) ![db](https://img.shields.io/badge/PostgreSQL-17-336791) ![pwa](https://img.shields.io/badge/PWA-iPhone%20%2F%20Android-3a99ea)

---

## Sumário

1. [Como funciona](#como-funciona)
2. [Rodar local com Docker](#rodar-local-com-docker)
3. [Instalar no iPhone / Android](#instalar-no-iphone--android)
4. [Variáveis de ambiente](#variáveis-de-ambiente)
5. [Desenvolvimento sem Docker](#desenvolvimento-sem-docker)
6. [Estrutura do projeto](#estrutura-do-projeto)
7. [API](#api)
8. [MCP: integrar outros sistemas](#mcp-integrar-outros-sistemas)
9. [Banco de dados](#banco-de-dados)
10. [Identidade visual](#identidade-visual)
11. [Deploy em devservice.com.br](#deploy-em-devservicecombr)
12. [Backup e manutenção](#backup-e-manutenção)
13. [Problemas comuns](#problemas-comuns)

---

## Como funciona

| Tela | O que faz |
|---|---|
| **Login** | Usuário e senha. Gera um token JWT válido por 30 dias, guardado no aparelho. |
| **Primeiro acesso** | Quem entra com senha provisória (usuário recém-criado, senha redefinida pelo admin ou o admin inicial) cai na tela **Crie sua senha** e só usa o app depois de trocar. A API também bloqueia (403) as outras rotas até a troca. |
| **Início** | Abas com cada produto, número grande e botões **−** e **+** (somam a "quantidade por toque" do produto). O botão do meio lança uma quantidade de uma vez, como entrada ou saída, com observação opcional. No topo: zerar, editar e mais opções (ajustar contagem, ver histórico, mudar a ordem). No celular, deslize para os lados para trocar de produto. |
| **Todos** | Todos os produtos em cards com − e +. Os produtos abaixo do estoque mínimo aparecem com a etiqueta **ESTOQUE BAIXO**. |
| **+ (central)** | Cadastra produto: nome, unidade (un, pct, kg…), quantidade por toque, alerta de estoque baixo e estoque inicial. |
| **Histórico** | Filtros por período (hoje, ontem, 7 dias, 30 dias, este mês, tudo ou datas escolhidas) e por produto. Mostra um resumo do período por produto (entradas, saídas, ajustes, saldo, estoque inicial → final) e a linha do tempo agrupada. |
| **Opções** | Sair da conta (também no menu lateral no PC), alterar a própria senha, vibração, manter a tela ligada, instruções de instalação e, para administradores, a gestão da equipe (criar usuário, redefinir senha, remover). |

**Histórico em três abas.**

- **Movimentos:** entradas, saídas e ajustes de estoque, com quem fez e quando.
- **Alterações:** toda criação ou mudança de cadastro, com quem fez, quando e o valor antes → depois. Vale para produto (nome, unidade, qtd. por toque, alerta, remoção e restauração) e, para admins, para usuários (criação, desativação, troca de senha).
- **Máquina do tempo:** escolha uma data e hora e veja o estoque de cada produto como estava naquele momento, com nome e alerta daquela época, quem fez a última contagem e a diferença para hoje.

Na tela Início e em Todos, cada produto mostra "Atualizado por Fulano às HH:MM".

**Agrupamento dos movimentos.** Em vez de uma linha por toque:

- **Automático (padrão):** toques seguidos da mesma pessoa no mesmo produto, com até 10 minutos entre eles, viram um lançamento só. Exemplo: `14:05 – 14:12 · 5KG · ▲ Entrada +12 · 85 → 97 pct · 12 lançamentos · João`.
- **Por hora / dia / semana / mês:** soma tudo de cada produto naquele intervalo.
- **Cada toque:** lista bruta, uma linha por movimento.

**Regras de negócio**

- O estoque nunca fica negativo: a API recusa a saída que deixaria o saldo abaixo de zero.
- Todo movimento registra o usuário, a data e hora, o tipo (entrada, saída, ajuste ou zerado), a quantidade e o saldo depois do movimento.
- "Ajustar contagem" grava a diferença como ajuste, para conferir o estoque físico sem perder o histórico.
- **Nada com histórico é apagado.** Remover produto (só administradores) é *soft delete*: ele sai da contagem, o histórico fica e dá para restaurar em **Opções → Produtos removidos**. Usuários também são só desativados, e o nome continua no histórico.
- A tabela `movements` tem um gatilho no Postgres que bloqueia UPDATE e DELETE, e as chaves estrangeiras são `ON DELETE RESTRICT`. Nem um comando manual no banco apaga o histórico sem antes remover essas proteções.
- Qualquer usuário pode cadastrar e editar produtos (nome, unidade, quantidade por toque, alerta mínimo). Só administradores removem produtos e gerenciam a equipe.
- Toques rápidos ficam numa fila no aparelho: a tela responde na hora e os pedidos chegam ao servidor em ordem.

## Rodar local com Docker

Pré-requisito: Docker Desktop (ou Docker Engine + Compose v2).

```bash
git clone git@github.com:LuccChagas/contador-estoque.git
cd contador-estoque
cp .env.example .env
# edite o .env: JWT_SECRET (openssl rand -hex 32) e ADMIN_PASSWORD
docker compose up -d --build
```

Abra **http://localhost:8080** e entre com `ADMIN_USER` / `ADMIN_PASSWORD` do `.env`.

- O administrador é criado só na primeira subida, com o banco vazio, e no primeiro login precisa criar a própria senha. Mudar `ADMIN_PASSWORD` no `.env` depois não altera nada.
- Para cadastrar a equipe: **Opções → Equipe → Adicionar usuário** com uma senha provisória. Cada pessoa cria a própria senha no primeiro acesso. **Senha** na lista redefine para uma provisória nova.
- Para abrir no celular na mesma rede Wi-Fi, use `http://IP-DO-SEU-COMPUTADOR:8080`.
- Comandos úteis:

```bash
docker compose logs -f app      # logs do backend
docker compose ps               # status
docker compose down             # para tudo (os dados ficam no volume pgdata)
docker compose down -v          # para e APAGA o banco
```

## Instalar no iPhone / Android

O atalho com tela cheia exige **HTTPS**, então instale a partir do domínio publicado (em `localhost` ou pelo IP da rede ele abre como site comum).

**iPhone:** abra o endereço no **Safari** → botão **Compartilhar** → **Adicionar à Tela de Início** → **Adicionar**.
**Android:** abra no **Chrome** → menu ⋮ → **Instalar app**.

O app guarda a "casca" (HTML, CSS, JS, fonte e ícones) em cache para abrir rápido. Os números sempre vêm do servidor.

## Variáveis de ambiente

| Variável | Obrigatória | Padrão | Descrição |
|---|---|---|---|
| `JWT_SECRET` | sim | — | Segredo para assinar os tokens. Mínimo de 32 caracteres. Se mudar, todos precisam entrar de novo. |
| `ADMIN_PASSWORD` | sim, na 1ª subida | — | Senha do primeiro administrador (mínimo de 8 caracteres). |
| `ADMIN_USER` | não | `admin` | Login do primeiro administrador. |
| `POSTGRES_PASSWORD` | não | `estoque` | Senha do Postgres. Use uma senha forte em produção. |
| `APP_PORT` | não | `8080` | Porta publicada no host. |
| `DATABASE_URL` | não | (compose monta) | String de conexão, se for usar outro Postgres. |
| `TZ_APP` | não | `America/Sao_Paulo` | Fuso usado para agrupar o histórico por hora, dia, semana e mês. |
| `PUBLIC_URL` | não | deduzido do pedido | Endereço público, sem barra no final. Em produção já vem no `docker-compose.prod.yml`. |
| `WEB_DIR` | não | `/app/web` | Pasta do frontend servida pelo Go. |

## Desenvolvimento sem Docker

```bash
# Postgres no Docker, expondo a porta
docker run -d --name estoque-db -p 5432:5432 \
  -e POSTGRES_DB=estoque -e POSTGRES_USER=estoque -e POSTGRES_PASSWORD=estoque postgres:17-alpine

cd backend
JWT_SECRET=$(openssl rand -hex 32) ADMIN_PASSWORD=senha-local-123 WEB_DIR=../web go run .
```

O frontend é HTML, CSS e JS puros, sem build: edite `web/` e recarregue a página. As migrações SQL em `backend/migrations/` rodam sozinhas ao iniciar.

## Estrutura do projeto

```
.
├── backend/                 # API em Go (net/http, sem framework)
│   ├── main.go              # configuração, rotas, servidor
│   ├── auth.go              # login, JWT, bcrypt, limite de tentativas
│   ├── products.go          # produtos e movimentos (entrada/saída/ajuste/zerar)
│   ├── history.go           # filtros e agrupamento do histórico
│   ├── users.go             # gestão da equipe (admin)
│   ├── mcp.go               # servidor MCP e ferramentas
│   ├── integrations.go      # chaves de integração e níveis de acesso
│   ├── oauth.go             # login OAuth para conectar o Claude
│   ├── db.go                # conexão, migrações embutidas, admin inicial
│   ├── httpx.go             # helpers HTTP, cabeçalhos de segurança, arquivos estáticos
│   └── migrations/001_init.sql
├── web/                     # PWA (servido pelo próprio Go)
│   ├── index.html
│   ├── app.css              # identidade visual Refrigério
│   ├── app.js               # telas, fila de toques, histórico
│   ├── sw.js                # service worker (cache da casca)
│   ├── manifest.webmanifest
│   ├── fonts/               # Archivo (variável, licença OFL)
│   └── icons/
├── Dockerfile               # build multi-stage, imagem final Alpine sem root
├── docker-compose.yml       # app + Postgres (local)
├── docker-compose.prod.yml  # produção no app-server (Traefik)
├── deploy/backup.sh         # backup diário da produção
└── .env.example
```

## API

Todas as rotas, menos `login` e `health`, exigem o cabeçalho `Authorization: Bearer <token>`. As respostas são JSON, e os erros vêm como `{"error": "mensagem"}`.

| Método | Rota | Corpo / parâmetros | Descrição |
|---|---|---|---|
| GET | `/api/health` | — | Verificação de saúde |
| POST | `/api/auth/login` | `{username, password}` | Retorna `{token, expires_at, user}`. Bloqueia o IP por 10 min após 8 erros. |
| GET | `/api/me` | — | Usuário logado |
| PUT | `/api/me/password` | `{current, new}` | Troca a própria senha e libera o acesso se ela era provisória |
| GET | `/api/products` | — | Produtos ativos, em ordem |
| POST | `/api/products` | `{name, unit?, step?, min_alert?, quantity?}` | Cria um produto (`quantity` = estoque inicial) |
| PUT | `/api/products/{id}` | `{name?, unit?, step?, min_alert?, clear_min_alert?}` | Edita um produto |
| DELETE | `/api/products/{id}` | — | Admin: arquiva o produto (soft delete) |
| GET | `/api/products/archived` | — | Admin: produtos removidos |
| POST | `/api/products/{id}/restore` | — | Admin: restaura um produto removido |
| POST | `/api/products/reorder` | `{ids: [3,1,2]}` | Muda a ordem das abas |
| POST | `/api/products/{id}/move` | `{kind, amount?, note?}` | `kind`: `in`, `out` (amount 0 = passo do produto), `set` (amount = valor final) ou `reset` |
| GET | `/api/audit` | `entity=product\|user`, `entity_id`, `from`, `to` | Registro de alterações (antes/depois, quem e quando). Não-admins veem só produtos |
| GET | `/api/snapshot` | `at` (RFC 3339, ex. `2026-12-16T15:00:00Z`) | Estado de todos os produtos naquele momento |
| GET | `/api/history` | `from`, `to` (AAAA-MM-DD), `products=1,2`, `group=auto\|hour\|day\|week\|month\|none` | `{groups, totals, truncated}` |
| GET | `/api/integrations` | — | Admin: endereço do MCP, chaves e aplicativos conectados |
| POST | `/api/integrations` | `{name, level}` | Admin: cria uma chave (`leitura`, `operacao` ou `admin`). Ela só aparece nesta resposta |
| DELETE | `/api/integrations/{id}` | — | Admin: revoga uma chave |
| DELETE | `/api/integrations/connections/{id}` | — | Admin: desconecta um aplicativo ligado por OAuth |
| GET | `/api/users` | — | Admin: lista a equipe |
| POST | `/api/users` | `{username, name?, password, is_admin?}` | Admin: cria um usuário com senha provisória |
| PUT | `/api/users/{id}/password` | `{password}` | Admin: redefine para uma senha provisória (troca obrigatória no próximo login) |
| DELETE | `/api/users/{id}` | — | Admin: desativa o usuário (o acesso cai na hora, o histórico fica) |
| POST | `/api/users/{id}/reactivate` | — | Admin: reativa um usuário |

Exemplo:

```bash
TOKEN=$(curl -s localhost:8080/api/auth/login -d '{"username":"admin","password":"..."}' | jq -r .token)
curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/api/products/1/move -d '{"kind":"in","amount":20,"note":"chegada do fornecedor"}'
curl -s -H "Authorization: Bearer $TOKEN" "localhost:8080/api/history?from=2026-12-01&to=2026-12-31&group=day"
```

## MCP: integrar outros sistemas

O app tem um servidor [MCP](https://modelcontextprotocol.io) em **`https://estoque.devservice.com.br/mcp`** (Streamable HTTP, sem sessão). As ferramentas usam as mesmas regras da tela: o estoque não fica negativo, o histórico é imutável, remover é *soft delete* e toda ação sai com o nome de quem fez.

### Conectar um sistema (chave)

1. Em **Opções → Integrações → Criar chave de integração**, dê o nome do sistema e escolha o nível. Só administradores fazem isso.
2. Copie a chave na hora. O banco guarda só o hash, então ela não aparece de novo.
3. No sistema, mande a chave no cabeçalho `Authorization: Bearer est_...`. Configuração típica de cliente MCP:

```json
{
  "mcpServers": {
    "estoque": {
      "type": "http",
      "url": "https://estoque.devservice.com.br/mcp",
      "headers": { "Authorization": "Bearer est_SUA_CHAVE" }
    }
  }
}
```

Use uma chave por sistema. Assim o histórico mostra qual deles movimentou, e dá para revogar um sem parar os outros. A chave vale só para o `/mcp`, não para a API da tela.

### Conectar o Claude (login)

Em **Configurações → Conectores → Adicionar conector personalizado**, cole o endereço do MCP. Abre a tela do estoque: entre com seu usuário e escolha o que o Claude pode fazer. No Claude Code: `claude mcp add --transport http estoque https://estoque.devservice.com.br/mcp`.

A conexão age em nome da pessoa e cai quando ela troca a senha, é desativada ou o administrador desconecta em **Opções → Integrações**.

### Ferramentas

| Nível | Ferramenta | O que faz |
|---|---|---|
| `leitura` | `listar_produtos` | Produtos e saldos, com busca e filtro de estoque baixo |
| `leitura` | `consultar_historico` | Movimentos e totais de um período |
| `leitura` | `estoque_em_data` | Saldos em uma data e hora do passado |
| `leitura` | `consultar_alteracoes` | Quem mudou o cadastro, com antes e depois |
| `operacao` | `registrar_entrada`, `registrar_saida` | Movimentam um ou mais produtos |
| `operacao` | `ajustar_contagem` | Define o saldo contado |
| `operacao` | `cadastrar_produto`, `editar_produto`, `reordenar_produtos` | Cadastro |
| `admin` | `remover_produto`, `restaurar_produto`, `listar_produtos_removidos` | Remoção (soft delete) |

Cada nível inclui os anteriores, e a conexão só enxerga as ferramentas do nível dela. A gestão de usuários fica de fora do MCP.

### Baixa de um pedido

```bash
curl -s https://estoque.devservice.com.br/mcp \
  -H "Authorization: Bearer $CHAVE" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"registrar_saida","arguments":{
        "referencia":"pedido-123","itens":[{"produto":"Gelo 5kg","quantidade":10},{"produto_id":2,"quantidade":1}]}}}'
```

- **Tudo ou nada:** se faltar estoque em um item, nenhum é baixado.
- **`referencia` evita baixa dupla:** repetir a mesma chamada devolve o resultado anterior com `ja_processado: true`. A mesma referência com outros itens é recusada. Ela vale por conexão, então cada sistema tem as suas.
- **Cancelamento:** registre uma entrada com outra referência, como `pedido-123-estorno`.
- **Erro de regra** (produto não encontrado, falta de estoque) vem com `isError: true` e a explicação no texto.

### Testes

Os testes sobem o servidor e usam o cliente MCP oficial. Precisam de um Postgres **descartável**:

```bash
cd backend
TEST_DATABASE_URL='postgres://estoque:estoque@localhost:5432/estoque_teste?sslmode=disable' go test ./...
```

## Banco de dados

- `users`: login, nome, hash bcrypt, se é administrador e `must_change_password` (senha provisória).
- `products`: nome, unidade, quantidade atual, passo, alerta mínimo, ordem e se está arquivado.
- `audit_log` (imutável): versões de produtos e usuários (`before`/`after` em JSONB, sem o hash da senha), gravadas por gatilhos no próprio Postgres. O autor vem de `app.user_id`, definido pela API em cada transação. Assim, nenhuma alteração passa sem registro.
- `movements` (imutável): uma linha por movimento, com produto, usuário, tipo, delta, saldo depois, observação e data. Tem índices por produto e data.
- `api_keys`, `oauth_clients`, `oauth_codes`, `oauth_grants`: acessos do MCP. Chaves e tokens ficam só como hash.
- `mcp_requests`: referências externas já processadas, com o resultado, para não movimentar duas vezes.

Para criar uma nova migração, adicione `backend/migrations/006_algo.sql`. Ela roda uma vez e fica registrada em `schema_migrations`.

## Identidade visual

O app segue o guia da Refrigério: só azuis e branco (marinho `#032146` como fundo, céu `#3a99ea` nos botões principais), tipografia **Archivo** (títulos em peso 800, expandidos e em caixa alta; rótulos em caixa alta com espaçamento largo), cantos vivos com chanfro no canto superior direito, etiquetas em paralelogramo e montanha low-poly facetada como detalhe. Não usa sombra, degradê nem formas arredondadas.

- Entradas aparecem em azul-céu com ▲, saídas em gelo com ▼ e ajustes em azul-claro. Não há verde nem vermelho.
- As cores ficam no topo de `web/app.css`.
- **Logo:** só sobre fundo branco, com margem livre de 1/4 da largura. Para ativar, coloque o arquivo oficial em `web/brand/logo.png` e troque o texto `Refrigério` (`.wordmark`) em `web/index.html` por `<img src="/brand/logo.png" alt="Refrigério">`.

## Deploy em devservice.com.br

Produção: **https://estoque.devservice.com.br**, no servidor `app-server`, pasta `/opt/contador-estoque`.
O Traefik do servidor (rede `proxy`) cuida do HTTPS. O Postgres fica só na rede interna, sem porta publicada.

O [`docker-compose.prod.yml`](docker-compose.prod.yml) é um arquivo completo: **não combine com o `docker-compose.yml`**. O serviço se chama `estoque-web`, e não `app`, porque o nginx de outro projeto na mesma rede encaminha para `http://app:8080`.

**Atualizar** (sempre com backup antes):

```bash
ssh app-server
cd /opt/contador-estoque
docker compose exec -T estoque-backup sh /backup.sh agora
git pull
docker compose up -d --build --wait
```

O `.env` do servidor (fora do git) tem `COMPOSE_FILE=docker-compose.prod.yml`, por isso os comandos não precisam de `-f`. Ele também guarda `JWT_SECRET`, `POSTGRES_PASSWORD` e `ADMIN_PASSWORD`. Nunca rode `docker compose down -v`: apaga o banco.

**DNS e certificado:** registro A `estoque` apontando para o IP do servidor, em "DNS only" no Cloudflare. Se o app subir antes de o DNS existir, o certificado falha. Depois de criar o registro, rode `docker compose restart estoque-web` para o Traefik tentar de novo.

**Backup em produção:** o serviço `estoque-backup` grava um backup por dia, a partir das 03:30, em `/opt/contador-estoque/backups` e mantém 30 dias. Os manuais (`manual-*`) não são apagados. Para restaurar, com o app parado:

```bash
docker compose stop estoque-web
gunzip -c backups/ARQUIVO.sql.gz | docker compose exec -T estoque-db psql -v ON_ERROR_STOP=1 -1 -U estoque estoque
docker compose start estoque-web
```

## Backup e manutenção

No ambiente local:

```bash
# backup
docker compose exec -T db pg_dump -U estoque estoque | gzip > backup-$(date +%F).sql.gz
# restaurar
gunzip -c backup-2026-12-16.sql.gz | docker compose exec -T db psql -U estoque estoque
```

## Problemas comuns

| Sintoma | Causa / solução |
|---|---|
| `defina JWT_SECRET no .env` | Falta o `.env`. Rode `cp .env.example .env` e preencha. |
| `JWT_SECRET precisa ter pelo menos 32 caracteres` | Gere com `openssl rand -hex 32`. |
| A senha do admin no `.env` não funciona | O admin só é criado com o banco vazio. Use a senha da primeira subida, ou rode `docker compose down -v` para recomeçar do zero (apaga os dados). |
| A porta 8080 está ocupada | Troque `APP_PORT` no `.env`. |
| No iPhone ele não vira app | Precisa de HTTPS e do Safari. |
| "Sessão expirada" | O token durou 30 dias ou o `JWT_SECRET` mudou. Entre de novo. |
