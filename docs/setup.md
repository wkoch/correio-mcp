# Instalação e CLI — P10

Requer macOS, Go 1.25.13 ou superior e Command Line Tools da Apple, com cgo habilitado. Testes de pseudoterminal usam Python 3 da biblioteca padrão. O cadastro usa binding Security.framework; não executa comandos com senha em argumentos. A compatibilidade real com Keychain/Expresso ainda precisa do aceite autorizado da P12.

## Build e instalação local

Na raiz do repositório:

```sh
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/correio-mcp" ./cmd/correio-mcp
"$HOME/.local/bin/correio-mcp" version
```

A versão inicial é 0.1.0. Use caminho absoluto no cliente MCP. `--help` mostra os comandos. Erros saem em stderr com código de saída 1; sucesso retorna 0. `serve` reserva stdout exclusivamente ao protocolo MCP. SIGINT/SIGTERM cancelam a execução; durante digitação da senha o terminal é restaurado antes de sair, exceto término forçado pelo sistema, como SIGKILL.

## Cadastro local

Execute em terminal interativo, substituindo os valores de exemplo:

```sh
"$HOME/.local/bin/correio-mcp" account add \
  --id trabalho \
  --host expresso.pr.gov.br \
  --port 993 \
  --username LOGIN_EXPLICITO \
  --email usuario@example.test
```

Host/porta são sugestão do perfil Expresso, não evidência de conexão validada. Informe o login exigido pelo provedor; o programa não remove domínio nem tenta variantes. A senha é solicitada em `/dev/tty`, com eco desativado, e enviada ao Keychain. Não há argumento, variável de ambiente, JSON ou entrada por pipe para senha. Ctrl-C cancela; Backspace apaga o último caractere e Ctrl-U limpa a entrada. O buffer de senha usado pela CLI é limpo após uso.

O diretório padrão no macOS é `~/Library/Application Support/correio-mcp`. Contém `config.json` 0600, com perfis sem senha, e `journal/` privado. O diretório deve ser 0700, pertencer ao usuário e não ser symlink; o arquivo deve ser regular, privado, sem hardlinks/symlink. Para outro local, informe caminho absoluto cujo diretório pai já exista:

```sh
"$HOME/.local/bin/correio-mcp" --data-dir /caminho/privado/correio-mcp account add \
  --id exemplo --host imap.example.test --username login --email usuario@example.test
```

`--data-dir` é opção global e deve vir antes do comando. Use o mesmo diretório em todos os comandos e no cliente MCP. Todas as instâncias usam o mesmo lock do journal: pare o servidor antes de cadastrar, verificar ou remover contas. Não apague o lock nem o journal para contornar execução em curso. Um único `serve` pode usar o diretório por vez.

Repetir `account add` com perfil idêntico atualiza a senha. O mesmo ID com outro host/login/e-mail/porta é recusado. Configuração e Keychain não formam uma transação: o perfil é sincronizado antes de gravar a senha. Se Keychain recusar, o perfil permanece e o comando pode ser repetido. A senha anterior não é deliberadamente apagada nessa falha. Não editar um perfil para reinterpretar operações históricas de outra conta.

## Diagnóstico e remoção

```sh
"$HOME/.local/bin/correio-mcp" account check --id trabalho
"$HOME/.local/bin/correio-mcp" account remove --id trabalho
```

`check` abre TLS, autentica e consulta capabilities; retorna JSON, sem ler mensagens. Pode provocar diálogo do Keychain. A chamada nativa ao Keychain não é cancelável por contexto e pode esperar interação do macOS.

`remove` apaga a credencial e depois remove o perfil local. Não exclui mensagens, pastas ou registros do journal. Se a gravação do perfil falhar após remover a credencial, repetir a remoção conclui a limpeza. Remover a última conta remove config.json; `serve` recusa iniciar até novo cadastro. Não reutilizar IDs para contornar resultados incertos. Faça backup privado do journal antes de mudanças manuais; nunca o coloque no Git.

## Integração MCP

Exemplo de entrada em um cliente que aceite `mcpServers`:

```json
{
  "mcpServers": {
    "correio": {
      "command": "/Users/SEU_USUARIO/.local/bin/correio-mcp",
      "args": ["serve"]
    }
  }
}
```

Substitua pelo caminho absoluto real. JSON não expande `$HOME` nem `~`. Para diretório alternativo, use `"args": ["--data-dir", "/caminho/privado/correio-mcp", "serve"]`. O formato de instalação varia por cliente; este exemplo descreve comando e argumentos, sem afirmar integração com cliente específico.

Após cadastro, o servidor anuncia onze ferramentas: leitura, pastas/flags, planos, aplicação, status, reconciliação e undo. Comece consultando account_status/list_folders. Movimentos exigem plano revisado e autorização explícita. Inspecione resultados por item e siga [recuperação](moves.md); nunca troque operation_id para repetir operação incerta.

## Evidência local

Testes cobrem configuração privada e atômica, lock concorrente, rejeição de arquivos inseguros/JSON com senha, cadastro e atualização com SecretStore fake, limpeza do buffer, falha do Keychain, conflito de perfil e remoção. Pseudoterminal sintético verifica eco desativado, digitação, Ctrl-C e timeout com restauração dos atributos. Executável compilado é iniciado pelo cliente oficial MCP: initialize, onze ferramentas, plano persistido e consulta após reinício; stdout sem texto extra e stderr vazio. Esses testes não acessam Keychain nem servidor IMAP real.

## Codex neste computador

Registrado em 2026-09-12 usando CLI local:

```sh
codex mcp add correio -- /Users/wkoch/.local/bin/correio-mcp serve
codex mcp get correio --json
```

Leitura da configuração confirmou `enabled: true`, transporte stdio, comando
absoluto e argumento serve, sem variáveis de credenciais. Configuração global
privada do Codex não é versionada. Nesta sessão as ferramentas novas ainda não
estavam disponíveis: iniciar nova sessão e chamar account_status para confirmar
carregamento pelo cliente. Não iniciar outro serve enquanto cliente mantém lock.
