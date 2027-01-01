# Backups de outros servidores

[← Voltar ao README](../README.md)

Um painel cuida dos backups de várias máquinas. Em cada uma roda um **agente**, que se conecta ao painel.

```
outro servidor                                    máquina do painel
Docker ──► executor ──► agente ────HTTPS────► painel ────► S3, R2 ou Drive
           sem rede     sem acesso ao Docker
```

## Requisitos

- **No painel:** [HTTPS configurado](https.md). O agente só aceita `http://` em `localhost`.
- **No servidor:** Linux (amd64 ou arm64) com Docker, systemd e `curl`.
- **Nenhuma porta aberta:** é o agente que chama o painel.

## Adicionar um servidor

1. No painel, abra **Servidores** e clique em **Adicionar servidor**.
2. Dê um nome, como `vps-loja`. Ele vira a pasta dos backups e não pode ser trocado depois.
3. Copie o comando e rode no servidor. Ele vale uma vez e vence em 15 minutos.
4. Espere a página mudar para **Conectado**.
5. Clique em **Cadastrar novo backup**.

### Permitir parar containers

Vem proibido. Se um backup de volume precisar parar um container durante a cópia, acrescente `--permitir-parada` no fim do comando. Para voltar atrás, reinstale com `--proibir-parada`.

## O que o agente pode fazer

| Ação | Agente e executor |
|---|---|
| Listar containers e volumes | Sim |
| Copiar bancos e volumes | Sim, somente leitura |
| Parar containers | Só com `--permitir-parada` |
| Apagar, alterar ou criar containers da aplicação | Não |
| Rodar comandos enviados pelo painel | Não |
| Ver a credencial da conta | Não |
| Ler ou apagar backups guardados | Não |

- **Agente:** fala com o painel e não acessa o Docker.
- **Executor:** acessa o Docker, não tem rede e só atende o agente. Está no grupo `docker`, o que equivale a root; por isso é pequeno e aceita poucas operações.

**Se o servidor for invadido**, o invasor pode copiar os dados daquela máquina e enviar cópias falsas dela, mas não alcança os backups guardados nem os outros servidores. **Revogar acesso**, na página do servidor, corta tudo na hora.

## Tráfego e conexão

- **Os dados passam pelo painel**, sem ficar em disco. Um backup de 20 GB usa 20 GB de entrada e 20 GB de saída na máquina dele.
- **Se a conexão cair** durante um envio, aquele backup falha e nada fica guardado pela metade.

## Atualizar

O agente precisa ser da mesma versão do painel. Depois de atualizar o painel, use **Reinstalar agente** na página de cada servidor.

A imagem Docker já traz os programas do agente. Na instalação com systemd, gere-os com `make agent` e copie a pasta `.data/agents` para `/var/lib/hub-backup/agents/`.

## Remover

Revogar o acesso não desinstala o agente. No servidor:

```bash
sudo systemctl disable --now hub-backup-agent hub-backup-executor
sudo rm -rf /etc/systemd/system/hub-backup-agent.service /etc/systemd/system/hub-backup-executor.service \
  /opt/hub-backup-agent /var/lib/hub-backup-agent /var/lib/hub-backup-executor
sudo systemctl daemon-reload
sudo userdel hub-backup-executor; sudo userdel hub-backup-agent
```

Depois, clique em **Excluir servidor** no painel. Os backups já guardados continuam na sua conta.

## Problemas comuns

| Situação | O que fazer |
|---|---|
| Página parada em **Aguardando conexão** | O comando pode ter vencido. Gere outro |
| **Fora do ar** | No servidor: `sudo journalctl -u hub-backup-agent -u hub-backup-executor -n 30` |
| Backup falha em arquivos grandes | Confira os limites do proxy em [HTTPS](https.md) |

## Sem systemd, ou para testar

```bash
hub-backup executor -socket /tmp/ex.sock
# em outro terminal
hub-backup agent -socket /tmp/ex.sock -panel http://127.0.0.1:8080 -code CODIGO -data ./agente
```

Depois da primeira vez, basta `-socket` e `-data`.
