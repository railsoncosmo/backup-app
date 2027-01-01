<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/imagens/logo-escuro.png">
    <img alt="Hub Backup" src="docs/imagens/logo-claro.png" width="460">
  </picture>
</h1>

<p align="center">
  Backup de bancos de dados e volumes Docker para <strong>AWS S3</strong>, <strong>Cloudflare R2</strong> e <strong>Google Drive</strong>, com painel web.
</p>

<p align="center">
  <a href="https://github.com/railsoncosmo/hub-backup/actions/workflows/testes.yml"><img alt="Testes" src="https://github.com/railsoncosmo/hub-backup/actions/workflows/testes.yml/badge.svg?branch=main"></a>
  <img alt="Go: 1.27" src="https://img.shields.io/badge/Go-1.27-3f68e0">
  <img alt="Docker: amd64 ou arm64" src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-3f68e0">
  <img alt="bancos: PostgreSQL ou MySQL ou MariaDB ou MongoDB" src="https://img.shields.io/badge/bancos-PostgreSQL%20%7C%20MySQL%20%7C%20MariaDB%20%7C%20MongoDB-3f68e0">
  <a href="LICENSE"><img alt="licença: MIT" src="https://img.shields.io/badge/licen%C3%A7a-MIT-3f68e0"></a>
</p>

<p align="center">
  <a href="#telas">Telas</a> ·
  <a href="#início-rápido">Início rápido</a> ·
  <a href="#configuração">Configuração</a> ·
  <a href="docs/restauracao.md">Restaurar</a> ·
  <a href="#segurança">Segurança</a>
</p>

---

Você instala no seu servidor, conecta a sua conta de armazenamento e agenda os backups. Cada um é **um arquivo comum**: baixe, descompacte e use, mesmo sem o painel.

> [!WARNING]
> **Versão beta.** Teste a restauração antes de depender dela e mantenha outra forma de backup por enquanto.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/imagens/painel-escuro.webp">
  <img alt="Painel com um backup em andamento, os próximos agendamentos e as últimas execuções" src="docs/imagens/painel-claro.webp">
</picture>

## Índice

- [Recursos](#recursos)
- [Telas](#telas)
- [Início rápido](#início-rápido)
- [Instalação](#instalação)
- [Configuração](#configuração)
  - [1. Primeiro acesso](#1-primeiro-acesso)
  - [2. Conectar uma conta](#2-conectar-uma-conta)
  - [3. Cadastrar um backup](#3-cadastrar-um-backup)
  - [4. Testar a restauração](#4-testar-a-restauração)
  - [5. Receber avisos](#5-receber-avisos)
  - [6. Proteger o painel](#6-proteger-o-painel)
- [Variáveis de ambiente](#variáveis-de-ambiente)
- [Onde ficam os backups](#onde-ficam-os-backups)
- [Manutenção](#manutenção)
- [Problemas comuns](#problemas-comuns)
- [Segurança](#segurança)
- [Desenvolvimento](#desenvolvimento)
- [Licença](#licença)

## Recursos

- **Bancos:** PostgreSQL, MySQL, MariaDB e MongoDB em containers, sem cadastrar a senha deles.
- **Volumes Docker**, com opção de parar containers durante a cópia.
- **Agendamento e limpeza** dos backups antigos, no prazo que você escolher.
- **Acompanhamento ao vivo**, histórico, logs e download pelo navegador.
- **Avisos no Telegram** de sucesso, falha ou backup que não rodou.
- **Vários servidores** num painel só, com [agentes de poucos privilégios](docs/servidores.md).
- **Verificação em duas etapas** opcional.

## Telas

Clique numa imagem para ampliar. Os dados são fictícios.

### Modo claro

<table>
  <tr>
    <td width="50%" align="center"><img alt="Lista de backups com frequência, conexão e prazo" src="docs/imagens/backups-claro.webp"><br><strong>Backups configurados</strong></td>
    <td width="50%" align="center"><img alt="Execuções por dia, com botões para baixar, restaurar e ver logs" src="docs/imagens/historico-claro.webp"><br><strong>Histórico</strong></td>
  </tr>
  <tr>
    <td width="50%" align="center"><img alt="Containers por projeto, mostrando quais têm backup" src="docs/imagens/containers-claro.webp"><br><strong>Containers</strong></td>
    <td width="50%" align="center"><img alt="Formulário de novo backup com resumo ao lado" src="docs/imagens/cadastro-claro.webp"><br><strong>Cadastro de backup</strong></td>
  </tr>
</table>

### Modo escuro

<table>
  <tr>
    <td width="50%" align="center"><img alt="Tela de login" src="docs/imagens/login-escuro.webp"><br><strong>Entrada</strong></td>
    <td width="50%" align="center"><img alt="Assistente para conectar Google Drive, S3 ou R2" src="docs/imagens/conexao-escuro.webp"><br><strong>Conexão, passo a passo</strong></td>
  </tr>
  <tr>
    <td width="50%" align="center"><img alt="Comandos de restauração já preenchidos" src="docs/imagens/restaurar-escuro.webp"><br><strong>Como restaurar</strong></td>
    <td width="50%" align="center"><img alt="Lista de containers no tema escuro" src="docs/imagens/containers-escuro.webp"><br><strong>Containers</strong></td>
  </tr>
</table>

### No celular

<p align="center">
  <img alt="Painel no celular, com os próximos agendamentos" src="docs/imagens/celular-claro.webp" width="300">
  &nbsp;&nbsp;
  <img alt="Histórico no celular, no tema escuro" src="docs/imagens/celular-escuro.webp" width="300">
</p>

## Início rápido

```bash
git clone https://github.com/railsoncosmo/hub-backup.git
cd hub-backup
docker compose up -d
docker exec hub-backup cat /data/senha-inicial
```

Abra `http://IP-DO-SERVIDOR:8080` e entre com o usuário `admin` e a senha que apareceu.

## Instalação

### Requisitos

- Linux, amd64 ou arm64.
- Docker com o plugin Compose.
- Uma conta na AWS, na Cloudflare ou no Google.

### Com Docker Compose (recomendado)

1. Baixe o projeto, como no [início rápido](#início-rápido).
2. No `docker-compose.yml`, ajuste o fuso horário em `TZ`.
3. Suba o painel:

   ```bash
   docker compose up -d
   ```

4. Confira se está no ar:

   ```bash
   docker compose ps       # deve mostrar "healthy" em até 30 segundos
   docker compose logs
   ```

### Com `docker run`

```bash
docker build -t hub-backup:latest .

docker run -d --name hub-backup --restart unless-stopped \
  -p 8080:8080 \
  -e TZ=America/Sao_Paulo \
  -v hub-backup-data:/data \
  -v /var/run/docker.sock:/var/run/docker.sock \
  hub-backup:latest
```

### Outras formas

- [Como serviço do Linux (systemd)](docs/instalacao-systemd.md)
- [Com domínio e HTTPS](docs/https.md)

> [!WARNING]
> As portas publicadas pelo Docker **não passam pelas regras do `ufw`**. Para limitar quem acessa o painel, use o firewall do provedor.

## Configuração

### 1. Primeiro acesso

O painel cria uma senha provisória, diferente em cada instalação.

1. Abra `http://IP-DO-SERVIDOR:8080`.
2. No servidor, veja a senha:

   ```bash
   docker exec hub-backup cat /data/senha-inicial
   ```

3. Entre com o usuário `admin` e essa senha.
4. Crie a sua senha, com pelo menos 12 caracteres.

A provisória é apagada, e o painel guarda só o hash da nova.

### 2. Conectar uma conta

É para ela que os backups vão. Clique no ícone de perfil, em **Minhas conexões**, e depois em **Cadastrar conexão**. O painel mostra cada passo; abaixo está o que separar antes.

<details>
<summary><strong>AWS S3</strong></summary>

1. Crie um bucket **privado**, de preferência numa região próxima do servidor.
2. No IAM, crie um usuário só para o backup.
3. Dê a ele a permissão de [`deploy/iam-policy.json`](deploy/iam-policy.json), trocando `NOME-DO-BUCKET`. O modelo vale para a pasta `backups`.
4. Em **Credenciais de segurança**, crie uma chave de acesso.

| No painel | Onde encontrar |
|---|---|
| Bucket e região | Página do bucket |
| Access Key ID e Secret Access Key | Chave criada no passo 4 |

Recomendado: uma regra de ciclo de vida que exclua **uploads multipart incompletos** depois de 7 dias. Eles sobram se o servidor cair durante um envio, e a AWS cobra por eles. Não mova os backups para o Glacier, porque o painel não conseguiria baixá-los.

</details>

<details>
<summary><strong>Cloudflare R2</strong></summary>

1. No R2, crie um bucket só para os backups.
2. Em **Gerenciar tokens de API**, crie um token com **Leitura e gravação de objetos**, restrito a esse bucket.

| No painel | Onde encontrar |
|---|---|
| Account ID | Página inicial do R2 |
| Bucket | Nome criado no passo 1 |
| Access Key ID e Secret Access Key | Aparecem ao criar o token |

</details>

<details>
<summary><strong>Google Drive</strong></summary>

> [!IMPORTANT]
> O Google só aceita endereços com `https://` ou `localhost`. Configure o [HTTPS](docs/https.md) antes ou abra o painel por um túnel: `ssh -L 8080:127.0.0.1:8080 usuario@servidor`, em `http://localhost:8080`.

No [Google Cloud](https://console.cloud.google.com), num projeto seu:

1. Ative a **Google Drive API**.
2. Em **Branding**, preencha o nome do app e os e-mails.
3. Em **Público-alvo**, escolha **Externo** e clique em **Publicar app**. Em modo de teste, o Google pede para reconectar a cada 7 dias.
4. Em **Clientes**, crie um cliente do tipo **Aplicativo da Web** e adicione o endereço de redirecionamento que o painel mostra.
5. Cole o **Client ID** e o **Client Secret** no painel.
6. Salve e clique em **Conectar com Google**.

O painel só enxerga os arquivos que ele mesmo criou, não o resto do seu Drive.

</details>

No fim, use **Testar conexão**: o painel grava, lê e apaga um arquivo pequeno. A primeira conexão vira a padrão dos novos backups.

### 3. Cadastrar um backup

Em **Backups**, clique em **Cadastrar novo backup**.

1. **Escolha o container** de origem. O painel preenche o tipo e os campos que conseguir descobrir.
2. **Confira o tipo:**

   | Tipo | O que copia | De onde vem a senha |
   |---|---|---|
   | PostgreSQL | Um banco ou todos | `POSTGRES_PASSWORD` |
   | MySQL / MariaDB | Um banco ou todos | `MYSQL_ROOT_PASSWORD` ou `MARIADB_ROOT_PASSWORD` |
   | MongoDB | Um banco ou todos | `MONGO_INITDB_ROOT_USERNAME` e `MONGO_INITDB_ROOT_PASSWORD` |
   | Volumes Docker | Os arquivos dos volumes | Não usa |

   A senha é lida dentro do próprio container, nas variáveis da imagem oficial.
3. **Escolha a conexão, a frequência** e por quantos dias guardar.
4. Clique em **Salvar e fazer backup agora** e acompanhe até aparecer **Sucesso**.

> [!NOTE]
> Para bancos, use o tipo do banco, e não o volume dele. Copiar o volume com o banco ligado pode gerar um backup inconsistente.

### 4. Testar a restauração

Faça isto uma vez agora e repita de vez em quando.

1. No **Histórico**, clique em **Baixar** e depois em **Como restaurar**.
2. Rode os comandos num **banco de teste**, porque eles substituem os dados.
3. Confira se os dados estão lá.

O [guia de restauração](docs/restauracao.md) também funciona sem o painel. Guarde uma cópia dele fora do servidor.

### 5. Receber avisos

**Telegram:** em **Meu perfil**, na seção **Webhooks**, clique em **Configurar**. O painel guia a criação do bot e encontra a conversa sozinho. Você escolhe os textos e se quer avisos de sucesso, de falha ou os dois.

**Slack, Discord e similares:** informe `BACKUP_WEBHOOK_URL`. Avisa só falhas.

**Se o servidor inteiro cair**, só um monitor de fora percebe:

1. Crie uma verificação no [Healthchecks](https://healthchecks.io) ou no Uptime Kuma (tipo *Push*), com intervalo de 5 minutos e tolerância de 10.
2. Coloque o endereço dela em `BACKUP_HEARTBEAT_URL`.

### 6. Proteger o painel

- [ ] Ative a **verificação em duas etapas** em **Meu perfil** e guarde os códigos de recuperação.
- [ ] Configure o [HTTPS](docs/https.md) se o painel for acessado pela internet.
- [ ] Limite a porta 8080 no firewall do provedor.
- [ ] Ative a verificação em duas etapas também na conta de armazenamento.
- [ ] Guarde uma [cópia do painel](#cópia-do-painel) fora do servidor.

## Variáveis de ambiente

Ficam em `environment`, no `docker-compose.yml`. Todas são opcionais. Depois de mudar, rode `docker compose up -d`.

| Variável | Padrão | Para quê |
|---|---|---|
| `TZ` | `America/Fortaleza` | Fuso dos agendamentos. O `docker-compose.yml` já traz `America/Sao_Paulo` |
| `BACKUP_HOST` | Nome do servidor | Nome desta máquina e pasta dos backups dela |
| `BACKUP_TRUSTED_PROXIES` | Vazio | IPs ou redes do seu [proxy reverso](docs/https.md), separados por vírgula |
| `BACKUP_WEBHOOK_URL` | Vazio | Avisa falhas no Slack, Discord e similares |
| `BACKUP_HEARTBEAT_URL` | Vazio | Endereço chamado a cada 5 minutos, para um monitor externo |
| `BACKUP_MAX_UPLOAD_GB` | `100` | Maior arquivo aceito de outro servidor |

> [!CAUTION]
> Dois painéis na mesma conta e pasta precisam de `BACKUP_HOST` diferentes. Com o mesmo nome, um apagaria os backups do outro.

## Onde ficam os backups

```
backups/                          pasta da conexão
└── vps-01/                       máquina (BACKUP_HOST)
    ├── banco-da-loja/            nome do backup
    │   ├── 2026-12-25_1800.sql.gz
    │   └── 2026-12-26_1800.sql.gz
    └── uploads/
        └── 2026-12-26_0230.tar.gz
```

| Tipo | Arquivo |
|---|---|
| PostgreSQL, MySQL, MariaDB | `.sql.gz` |
| MongoDB | `.archive.gz` |
| Volumes | `.tar.gz` |

- **Cada backup é completo.** O espaço usado é o tamanho compactado vezes a quantidade de cópias.
- **Nada fica no disco do servidor:** os dados vão direto para a conta.
- **O nome final só aparece depois do envio conferido.** Até lá, o arquivo termina em `.enviando`.
- **A limpeza só roda depois de um backup que deu certo.** Se um arquivo vier com menos da metade do tamanho do maior anterior, ela para e o painel avisa.
- **Limite:** cerca de 300 GB por arquivo, já compactado.

## Manutenção

### Atualizar

```bash
git pull
docker compose up -d --build
```

Suas configurações ficam no volume `hub-backup-data`. Se usa outros servidores, [reinstale os agentes](docs/servidores.md#atualizar).

### Recuperar o acesso

| Situação | Comando |
|---|---|
| Esqueceu a senha | `docker exec hub-backup hub-backup reset-password` |
| Perdeu o celular e os códigos | `docker exec hub-backup hub-backup disable-2fa` |

### Cópia do painel

O volume `hub-backup-data` guarda as conexões, os agendamentos, o histórico e as chaves. Para copiá-lo:

```bash
docker compose stop
docker run --rm -v hub-backup-data:/data:ro -v "$PWD":/copia alpine tar -czf /copia/painel.tar.gz -C /data .
docker compose start
```

> [!WARNING]
> Essa cópia permite abrir as credenciais das suas conexões. Guarde-a num lugar seguro.

Para devolver a cópia, inclusive em outro servidor, rode na pasta do arquivo, com o painel parado:

```bash
docker run --rm -v hub-backup-data:/data -v "$PWD":/copia alpine tar -xzf /copia/painel.tar.gz -C /data
```

Sem ela, basta cadastrar tudo de novo: os backups na sua conta não dependem do painel.

### Remover

```bash
docker compose down       # remove o painel e mantém os dados dele
docker compose down -v    # apaga também conexões, agendamentos e histórico
```

Os backups já enviados continuam na sua conta.

## Problemas comuns

| Situação | O que fazer |
|---|---|
| A página não abre | Confira o firewall do provedor e `docker compose logs` |
| "O Docker não está respondendo" | Confira se o socket `/var/run/docker.sock` está no `docker-compose.yml` |
| Google recusa o endereço | Abra o painel por `https://` ou `localhost`. Veja [Google Drive](#2-conectar-uma-conta) |
| Muitas tentativas de login | Espere o tempo indicado. Um navegador que já entrou não é afetado por tentativas de outras pessoas |
| O container do banco está parado | Ligue-o e clique em **Fazer backup** |
| O painel estava desligado no horário | Ele avisa ao voltar, mas não refaz o backup. Clique em **Fazer backup** |
| Backup de volume com alerta | Alguns arquivos não puderam ser lidos. O log mostra quais, e os backups anteriores ficam por mais 30 dias |
| O painel ignora o HTTPS | Informe o proxy em `BACKUP_TRUSTED_PROXIES`. Veja [HTTPS](docs/https.md) |

## Segurança

**O que você precisa saber antes de usar:**

- **O painel acessa o Docker, o que equivale a root no servidor.** Não o exponha na internet sem HTTPS e sem a verificação em duas etapas.
- **Os backups não têm senha.** Quem entrar na sua conta de armazenamento consegue lê-los.

**O que o painel faz:**

- **Credenciais** das conexões e do Telegram criptografadas no banco (AES-256-GCM). Elas não voltam para o navegador.
- **Login** com limite de tentativas, sessões de 12 horas que podem ser encerradas e senha guardada só como hash.
- **Senha provisória** fora do log, num arquivo que só o root lê.
- **Backups** lidos em modo somente leitura, com nomes validados e sem texto do usuário no shell.
- **Agentes** sem acesso ao Docker e sem a credencial da conta. Veja [o que eles podem fazer](docs/servidores.md#o-que-o-agente-pode-fazer).

Encontrou uma falha? Siga o [SECURITY.md](SECURITY.md) e não abra uma issue pública.

## Desenvolvimento

Para rodar o projeto no seu computador, você precisa de Go e Docker:

```bash
cp deploy/config.example.json config.dev.json   # o Git ignora este arquivo
go run ./cmd/hub-backup gen-secret              # rode duas vezes: session_secret e secret_key
go run ./cmd/hub-backup hash-password           # admin.password_hash
make dev                                        # recompila a cada arquivo salvo
make test                                       # roda os testes
```

No `config.dev.json`, cole os valores gerados, troque `data_dir` por `.data` e `docker_bin` pelo resultado de `which docker`.

<details>
<summary>Estrutura do código</summary>

```
cmd/hub-backup/        main: serve | agent | executor | hash-password | gen-secret | show-password | reset-password | disable-2fa
internal/auth          senha, duas etapas (TOTP), limite de tentativas
internal/config        leitura e validação do config.json
internal/store         SQLite (jobs, execuções, logs) — modernc.org/sqlite, sem CGO
internal/vault         arquivos na conta: enviar, conferir, listar, ler e apagar, com o rclone em container
internal/dest          destinos: S3/R2/Drive → endereço + credenciais; OAuth do Google
internal/secret        AES-256-GCM das credenciais no SQLite
internal/source        comandos de cópia (pg_dump, mysqldump/mariadb-dump, mongodump, tar)
internal/engine        a cópia em si (dump ou tar → gzip), usada pelo painel e pelo executor
internal/executor      nos outros servidores: a parte com acesso ao Docker, só de leitura
internal/fleet         conexão entre o painel e os agentes dos outros servidores
internal/runner        fila (1 por vez em cada servidor), nomes, limpeza dos antigos, webhook
internal/events        avisos em memória do que mudou, entregues às telas por WebSocket
internal/scheduler     robfig/cron/v3 com recarga a quente
internal/web           painel (templates + CSS/JS embutidos)
deploy/                systemd, exemplo de config, política IAM
```

</details>

## Licença

Copyright (C) 2026 Railson Cosmo

[MIT](LICENSE). Você pode usar, modificar, distribuir e vender, desde que mantenha o aviso de copyright e o texto da licença.

As fontes Manrope e Outfit têm licença própria, a SIL Open Font License, em `internal/web/static/fonts`.
