# Restaurar um backup

[← Voltar ao README](../README.md)

> [!TIP]
> Guarde uma cópia desta página fora do servidor. Você vai precisar dela justamente quando o painel não existir mais.

## Com o painel

No **Histórico**, clique em **Como restaurar**. O painel mostra os comandos daquele backup, com o arquivo e o container já preenchidos.

## Sem o painel

### 1. Baixe o arquivo

No site da sua conta (Google Drive, AWS ou Cloudflare), abra `pasta-da-conexão/máquina/nome-do-backup/`. O nome do arquivo é a data e a hora do backup, como `2026-12-26_1800.sql.gz`.

### 2. Rode os comandos

Rode na máquina do container, na pasta do arquivo. Os comandos valem para macOS, Linux e Windows (PowerShell) e **substituem os dados atuais**. Troque `ARQUIVO`, `CONTAINER` e `VOLUME` pelos seus nomes.

```bash
# PostgreSQL. Backup de um banco só: troque o último "postgres" pelo nome dele
docker cp ARQUIVO.sql.gz CONTAINER:/tmp/restaurar.gz
docker exec CONTAINER sh -c 'gunzip -c /tmp/restaurar.gz | PGPASSWORD=${PGPASSWORD:-$POSTGRES_PASSWORD} psql -q -o /dev/null -U postgres -d postgres'

# MySQL / MariaDB
docker cp ARQUIVO.sql.gz CONTAINER:/tmp/restaurar.gz
docker exec CONTAINER sh -c 'gunzip -c /tmp/restaurar.gz | MYSQL_PWD=${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD} $(command -v mysql || command -v mariadb) -uroot'

# MongoDB
docker cp ARQUIVO.archive.gz CONTAINER:/tmp/restaurar.gz
docker exec CONTAINER sh -c 'gunzip -c /tmp/restaurar.gz | mongorestore --archive --drop ${MONGO_INITDB_ROOT_USERNAME:+-u $MONGO_INITDB_ROOT_USERNAME -p $MONGO_INITDB_ROOT_PASSWORD --authenticationDatabase admin}'

# Bancos: apague a cópia no fim
docker exec -u 0 CONTAINER rm /tmp/restaurar.gz

# Volume (pare antes o container que o usa)
docker run --rm -v VOLUME:/destino -v "${PWD}:/origem" alpine tar -xzf /origem/ARQUIVO.tar.gz -C /destino --strip-components=1 VOLUME
```

Só para conferir o conteúdo, sem restaurar: `gunzip -k ARQUIVO.sql.gz` abre um `.sql` comum, e `tar -xzf ARQUIVO.tar.gz`, os arquivos do volume. No Windows, o 7-Zip abre os dois.

> [!IMPORTANT]
> Teste uma restauração de vez em quando, num ambiente separado. Backup que nunca foi restaurado não é garantia.

## Backups do formato antigo

Versões anteriores usavam o restic: na conta, são as pastas com `config`, `data`, `index`, `keys` e `snapshots`. Elas não são convertidas nem apagadas. Para abri-las, baixe a pasta inteira e instale o [restic](https://restic.net):

```bash
restic -r PASTA --no-lock snapshots
restic -r PASTA --no-lock restore latest --target saida
```

Se a senha tiver sido removida, acrescente `--insecure-no-password`. Para ver a senha de uma conexão antiga: `hub-backup show-password -config /etc/hub-backup/config.json "Nome da conexão"`. Quando não precisar mais delas, apague essas pastas no site da sua conta.
