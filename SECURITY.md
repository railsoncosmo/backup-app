# Segurança

## Como relatar uma falha

**Não abra uma issue pública.** Use **Security → Report a vulnerability** na página do projeto no GitHub: o relato fica visível só para quem mantém o projeto.

Conte, se puder:

- a versão (ou o commit) e como o painel está instalado;
- os passos para reproduzir e o que um invasor conseguiria fazer;
- uma sugestão de correção, se tiver.

Não inclua senhas, chaves nem dados reais. Teste só em instalações suas.

Não há prazo garantido de resposta. Depois da correção, a falha é divulgada, com crédito a quem relatou, se a pessoa quiser.

## Versões com correção

Só a versão mais recente recebe correções.

## O que já é conhecido

Isto faz parte do desenho e está explicado no README, em **Segurança**:

- O painel e o executor dos agentes acessam o Docker, o que equivale a root na máquina deles.
- Os backups são arquivos comuns, sem senha: quem entra na conta de armazenamento consegue lê-los.
- Sem HTTPS, a senha e os downloads passam pela rede sem criptografia.
- Quem copia o volume do painel leva junto as chaves que abrem as credenciais das conexões.

Uma forma de ir **além** desses limites é uma falha, e queremos saber.
