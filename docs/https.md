# HTTPS com proxy reverso

[← Voltar ao README](../README.md)

O painel atende por HTTP. O HTTPS fica por conta de um proxy reverso seu, como Caddy, Nginx ou Traefik.

**Você precisa de HTTPS para:** proteger a senha e os downloads, conectar o Google Drive e adicionar outros servidores.

## 1. Aponte o domínio

Crie um registro DNS, como `backup.exemplo.com`, para o IP do servidor. Se usa a Cloudflare, deixe o registro como **somente DNS**: o proxy dela limita o tamanho dos envios dos agentes.

## 2. Feche a porta do painel

Com o proxy na mesma máquina, publique a porta só para ela. No `docker-compose.yml`:

```yaml
ports:
  - "127.0.0.1:8080:8080"
```

## 3. Configure o proxy

### Caddy

Obtém o certificado sozinho e já repassa o WebSocket.

```caddyfile
backup.exemplo.com {
	reverse_proxy 127.0.0.1:8080
}
```

### Nginx

```nginx
server {
    listen 443 ssl;
    server_name backup.exemplo.com;

    ssl_certificate     /etc/letsencrypt/live/backup.exemplo.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/backup.exemplo.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;

        # WebSocket: telas ao vivo e agentes
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";

        # Envios longos dos outros servidores
        client_max_body_size 0;
        proxy_request_buffering off;
        client_body_timeout 1h;
        proxy_send_timeout 1h;
        proxy_read_timeout 1h;
    }
}
```

> [!WARNING]
> Não repasse o `X-Forwarded-For` que o visitante mandou. Ele poderia inventar um endereço a cada tentativa de login.

## 4. Diga ao painel quem é o proxy

Sem isto, o painel ignora o que o proxy informa sobre HTTPS e sobre o endereço de quem acessa.

1. Abra o painel pelo domínio, uma vez.
2. Veja o endereço do proxy no log:

   ```bash
   docker logs hub-backup 2>&1 | grep X-Forwarded-For
   ```

3. Coloque-o no `docker-compose.yml`. Aceita IPs e redes, separados por vírgula:

   ```yaml
   environment:
     BACKUP_TRUSTED_PROXIES: 172.18.0.1
   ```

4. Aplique com `docker compose up -d`.

Na instalação com systemd, o campo é `trusted_proxies`: `["127.0.0.1"]` se o proxy roda na mesma máquina.

## 5. Confira

Abra `https://backup.exemplo.com` e entre. Em **Servidores**, o comando de um servidor novo deve começar com `https://`. Se começar com `http://`, revise o passo 4.
