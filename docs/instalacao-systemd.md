# Instalar sem Docker para o painel (systemd)

[← Voltar ao README](../README.md)

O painel roda como um serviço do Linux. O Docker continua necessário, porque é nele que estão os containers e volumes a copiar. Para a maioria dos casos, prefira a [instalação com Docker](../README.md#instalação).

## Passo a passo

```bash
# 1. Build (na sua máquina)
make deps build                         # gera dist/hub-backup
scp dist/hub-backup vps:/tmp/

# 2. Na VPS
sudo useradd --system --home /var/lib/hub-backup --shell /usr/sbin/nologin hub-backup
sudo install -d -o root -g root /opt/hub-backup
sudo install -m 755 /tmp/hub-backup /opt/hub-backup/
sudo install -d -o hub-backup -g hub-backup -m 750 /etc/hub-backup

# 3. Configuração
/opt/hub-backup/hub-backup gen-secret        # → session_secret
/opt/hub-backup/hub-backup gen-secret        # → secret_key (outra execução, outro valor)
/opt/hub-backup/hub-backup hash-password     # → admin.password_hash
sudo cp deploy/config.example.json /etc/hub-backup/config.json      # edite e cole os valores acima
sudo chown hub-backup:hub-backup /etc/hub-backup/*  &&  sudo chmod 600 /etc/hub-backup/*

# 4. Serviço (os destinos são cadastrados depois, no painel)
sudo cp deploy/hub-backup.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now hub-backup
journalctl -u hub-backup -f
```

Depois, siga a [configuração do README](../README.md#configuração). Nesta instalação não há senha provisória: vale a que você definiu no `hash-password`.

## Arquivo de configuração

`/etc/hub-backup/config.json`, a partir de [`deploy/config.example.json`](../deploy/config.example.json):

| Campo | Obrigatório | Para quê |
|---|:---:|---|
| `session_secret` | Sim | Assina os cookies de acesso. Gere com `gen-secret` |
| `secret_key` | Sim | Criptografa as credenciais das conexões. Gere com `gen-secret`, outro valor |
| `admin.user`, `admin.password_hash` | Sim | Usuário e hash da senha. Gere com `hash-password` |
| `host` | Sim | Nome desta máquina e pasta dos backups dela. Deve ser único em cada painel |
| `listen` | Não | Endereço do painel. Padrão: `127.0.0.1:8080` |
| `timezone` | Não | Fuso dos agendamentos. Padrão: `America/Fortaleza` |
| `data_dir` | Não | Pasta do banco. Padrão: `/var/lib/hub-backup` |
| `docker_bin` | Não | Caminho do Docker. Padrão: `/usr/bin/docker` |
| `trusted_proxies` | Não | IPs ou redes do seu [proxy reverso](https.md) |
| `secure_cookie` | Não | `true` força cookies só por HTTPS |
| `max_run_minutes` | Não | Tempo máximo de cada backup. Padrão: `180` |
| `max_upload_gb` | Não | Maior arquivo aceito de outro servidor. Padrão: `100` |
| `webhook_url` | Não | Avisa falhas no Slack, Discord e similares |
| `heartbeat_url` | Não | Endereço chamado a cada 5 minutos, para um monitor externo |

> [!WARNING]
> Guarde uma cópia deste arquivo. Sem a `secret_key`, as credenciais das conexões não abrem.

## Acesso ao painel

Por padrão, ele só atende na própria máquina. Escolha uma forma:

- **Túnel SSH:** `ssh -L 8080:127.0.0.1:8080 usuario@servidor` e abra `http://localhost:8080`.
- **Rede privada (VPN):** troque `listen` pelo IP da interface da VPN.
- **Domínio com HTTPS:** veja [HTTPS com proxy reverso](https.md).

## Comandos

Rode com o mesmo usuário do serviço, `sudo -u hub-backup`:

| Comando | O que faz |
|---|---|
| `hub-backup reset-password -config /etc/hub-backup/config.json` | Cria uma senha provisória |
| `hub-backup disable-2fa -config /etc/hub-backup/config.json` | Desativa a verificação em duas etapas |
| `journalctl -u hub-backup -f` | Acompanha o log |

Mudar `admin.password_hash` no arquivo e reiniciar também anula a senha trocada pelo painel.
