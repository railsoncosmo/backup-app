"""Usa a imagem recém-criada como um usuário faria: entra com a senha
provisória, cria a sua, conecta uma conta e faz o backup de um Postgres.
O armazenamento é um S3 de mentira, num container. Só para o CI."""
import gzip, html, http.cookiejar, json, re, subprocess, time, urllib.error, urllib.parse, urllib.request

PAINEL = "http://127.0.0.1:8080"


class SemRedirecionar(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a):
        return None


web = urllib.request.build_opener(SemRedirecionar, urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))


def abrir(caminho, campos=None):
    dados = None if campos is None else urllib.parse.urlencode(campos).encode()
    try:
        r = web.open(urllib.request.Request(PAINEL + caminho, dados, {"Origin": PAINEL}), timeout=30)
    except urllib.error.HTTPError as e:
        r = e
    return r.status, r.headers.get("Location", ""), r.read().decode(errors="replace")


def docker(*args, entrada=None):
    return subprocess.run(["docker", *args], input=entrada, check=True, capture_output=True).stdout


def esperar(oque, teste, segundos=60):
    for _ in range(segundos):
        try:
            if v := teste():
                return v
        except (OSError, subprocess.CalledProcessError):
            pass
        time.sleep(1)
    raise SystemExit(f"FALHOU: {oque}")


def conferir(oque, ok, detalhe=""):
    if not ok:
        raise SystemExit(f"FALHOU: {oque} {detalhe}")
    print("ok:", oque)


esperar("painel saudável", lambda: docker("inspect", "-f", "{{.State.Health.Status}}", "hub-backup").strip() == b"healthy")
conferir("container saudável", True)

# O painel escolhe o endereço do R2 pela conta; aqui, uma imagem do rclone o troca pelo S3 de mentira.
rclone = re.search(r'RcloneImage = "([^"]+)"', open("internal/config/config.go").read())[1]
docker("run", "-d", "--name", "s3", "--entrypoint", "sh", rclone, "-c",
       "mkdir -p /s3/ensaio && exec rclone serve s3 /s3 --addr :9000 --auth-key chave,segredo")
ip = docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "s3").decode().strip()
docker("build", "-t", "rclone-ensaio", "-", entrada=f"""FROM {rclone}
RUN printf '#!/bin/sh\\nexport RCLONE_CONFIG_BACKUP_ENDPOINT=http://{ip}:9000 RCLONE_CONFIG_BACKUP_FORCE_PATH_STYLE=true\\nexec rclone "$@"\\n' > /ensaio.sh && chmod 755 /ensaio.sh
ENTRYPOINT ["/ensaio.sh"]
""".encode())
cfg = json.loads(docker("exec", "hub-backup", "cat", "/data/config.json"))
cfg["rclone_image"] = "rclone-ensaio"
docker("exec", "-i", "hub-backup", "sh", "-c", "cat > /data/config.json", entrada=json.dumps(cfg).encode())
docker("restart", "hub-backup")
esperar("painel de volta", lambda: abrir("/healthz")[0] == 200)

docker("run", "-d", "--name", "loja-db", "-e", "POSTGRES_PASSWORD=ensaio", "postgres:17-alpine")
esperar("Postgres pronto", lambda: docker("exec", "loja-db", "psql", "-h", "127.0.0.1", "-U", "postgres", "-c", "select 1"))
docker("exec", "loja-db", "psql", "-U", "postgres", "-c", "create table produtos as select 'cafe-do-ensaio' as nome")

provisoria = docker("exec", "hub-backup", "cat", "/data/senha-inicial").decode().strip()
abrir("/login", {"user": "admin", "password": provisoria})
conferir("senha provisória só abre a troca de senha", abrir("/")[1] == "/welcome")
abrir("/welcome", {"new": "senha-do-ensaio-1", "again": "senha-do-ensaio-1"})
conferir("painel aberto com a senha nova", abrir("/")[0] == 200)
conferir("senha provisória apagada", b"senha-inicial" not in docker("exec", "hub-backup", "ls", "/data"))

abrir("/connections", {"kind": "r2", "name": "Ensaio", "path": "backups", "r2_bucket": "ensaio", "r2_account_id": "a" * 32,
                       "r2_access_key_id": "chave", "r2_secret_access_key": "segredo"})
r = abrir("/jobs", {"name": "Banco da loja", "type": "postgres", "source_container": "loja-db", "container": "loja-db", "db_user": "postgres",
                    "cron_expr": "0 3 * * *", "keep_days": "7", "destination_id": "1", "enabled": "on"})
conferir("backup cadastrado", r[0] == 303, re.findall(r'field-err">([^<]+)', r[2]))
abrir("/jobs/1/run", {})


def arquivo():
    achados = docker("exec", "s3", "find", "/s3/ensaio", "-name", "*.sql.gz").decode().split()
    return achados and achados[0]


caminho = esperar("backup enviado", arquivo)
conferir("caminho do arquivo", "/banco-da-loja/" in caminho, caminho)
conferir("dump com os dados", b"cafe-do-ensaio" in gzip.decompress(docker("exec", "s3", "cat", caminho)))
esperar("histórico com Sucesso", lambda: "Sucesso" in abrir("/runs/1")[2])
conferir("histórico com Sucesso", True)
# Um segundo servidor: o instalador de verdade, com systemd, nesta mesma máquina.
abrir("/servers", {"name": "srv-loja"})
comando = html.unescape(re.search(r"<pre>(curl [^<]+)</pre>", abrir("/servers/srv-loja")[2])[1])
instalador = subprocess.run(["bash", "-c", comando], capture_output=True, text=True)
conferir("agente instalado pelo comando do painel", instalador.returncode == 0, instalador.stdout + instalador.stderr)
esperar("servidor conectado", lambda: 'b-sucesso">Conectado' in abrir("/servers/srv-loja")[2])
ativos = subprocess.run(["systemctl", "is-active", "hub-backup-agent", "hub-backup-executor"], capture_output=True, text=True).stdout.split()
conferir("serviços do agente ativos", ativos == ["active", "active"], ativos)
grupos = subprocess.run(["id", "-nG", "hub-backup-agent"], capture_output=True, text=True).stdout.split()
conferir("agente sem acesso ao Docker", "docker" not in grupos, grupos)
r = abrir("/jobs", {"name": "Loja pelo agente", "type": "postgres", "server": "srv-loja", "source_container": "loja-db",
                    "container": "loja-db", "db_user": "postgres", "cron_expr": "0 4 * * *", "keep_days": "7",
                    "destination_id": "1", "enabled": "on"})
conferir("backup do outro servidor cadastrado", r[0] == 303, re.findall(r'field-err">([^<]+)', r[2]))
abrir("/jobs/2/run", {})
esperar("backup pelo agente com Sucesso", lambda: "Sucesso" in abrir("/runs/2")[2])
achados = docker("exec", "s3", "find", "/s3/ensaio", "-path", "*/srv-loja/loja-pelo-agente/*.sql.gz").decode().split()
conferir("dump do agente com os dados", achados and b"cafe-do-ensaio" in gzip.decompress(docker("exec", "s3", "cat", achados[0])), achados)

conferir("nenhum container temporário sobrando", b"hub-backup-" not in docker("ps", "-a", "--format", "{{.Names}}"))
