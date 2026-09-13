# Instalação e CLI — P10

Requer macOS, Go 1.25.13 ou superior e Command Line Tools da Apple, com cgo habilitado. Testes de pseudoterminal usam Python 3 da biblioteca padrão. O cadastro usa binding Security.framework; não executa comandos com senha em argumentos. A compatibilidade real com Keychain/Expresso ainda precisa do aceite autorizado da P12.

## Build e instalação local

Na raiz do repositório:

```sh
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/correio-mcp" ./cmd/correio-mcp
"$HOME/.local/bin/correio-mcp" version
```

A versão atual é 0.2.0. Use caminho absoluto no cliente MCP. `--help` mostra os comandos. Erros saem em stderr com código de saída 1; sucesso retorna 0. `serve` reserva stdout exclusivamente ao protocolo MCP. SIGINT/SIGTERM cancelam a execução; durante digitação da senha o terminal é restaurado antes de sair, exceto término forçado pelo sistema, como SIGKILL.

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

`--data-dir` é opção global e deve vir antes do comando. Use o mesmo diretório em todos os comandos e no cliente MCP. Várias instâncias de `serve` podem permanecer abertas. Cada chamada de ferramenta adquire o mesmo lock exclusivo, recarrega o journal e só libera o lock após concluir a operação inteira. Inicialização e tools/list não abrem o journal. A espera pelo lock é cancelável e entra no prazo de 30 s da ferramenta; se expirar, a operação aguardando não começa. Não apague o lock nem o journal.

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

Após cadastro, o servidor anuncia 16 ferramentas: leitura, pastas/flags, planos, aplicação, status, reconciliação e undo. Comece consultando account_status/list_folders. Movimentos exigem plano revisado e autorização explícita. Inspecione resultados por item e siga [recuperação](moves.md); nunca troque operation_id para repetir operação incerta.

## Evidência local

Testes cobrem configuração privada e atômica, lock concorrente, rejeição de arquivos inseguros/JSON com senha, cadastro e atualização com SecretStore fake, limpeza do buffer, falha do Keychain, conflito de perfil e remoção. Pseudoterminal sintético verifica eco desativado, digitação, Ctrl-C e timeout com restauração dos atributos. Executável compilado é iniciado pelo cliente oficial MCP: initialize, 16 ferramentas, plano persistido e consulta após reinício; stdout sem texto extra e stderr vazio. Esses testes não acessam Keychain nem servidor IMAP real.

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
carregamento pelo cliente. A versão 0.1.1 corrige a disputa entre sessões; o aceite em duas tarefas do Codex após atualização continua pendente.


## Múltiplas sessões: arquitetura e comandos locais

A versão 0.1.0 mantinha o journal aberto por toda a vida de cada processo stdio. O segundo processo falhava antes de anunciar ferramentas. A versão 0.1.1 mantém o mesmo formato e o mesmo lock exclusivo, com propriedade por operação completa. O lock cobre leitura do estado, recuperação, intenção, efeitos IMAP, checkpoints e resultado durável. Apenas após fechar o Store outra chamada pode entrar. Não há journal por sessão, daemon, socket, porta, eleição de líder ou processo auxiliar.

Isso serializa **todas** as ferramentas no diretório, inclusive entre contas. O journal inteiro é recarregado a cada chamada (até os limites existentes de 10.000 registros/64 MiB); há custo de leitura e nenhuma garantia de fila FIFO. Sob carga, uma chamada pode atingir o prazo de 30 s enquanto aguarda. Esse é o compromisso adotado para preservar a segurança sem introduzir o ciclo de vida de um serviço. Cursores continuam válidos entre chamadas da mesma sessão e não são transferíveis entre sessões/reinícios.

| Comando | Com sessões abertas |
|---|---|
| `account check` | Aguarda o lock até 30 s, recarrega o perfil e mantém exclusividade durante o diagnóstico. |
| `account add` | Aguarda o lock antes de acessar Keychain ou pedir senha; mantém exclusividade durante cadastro/atualização. |
| `account remove` | Aguarda o lock; exclui credencial/perfil com exclusividade, preservando o journal. |
| `serve` | Inicializa com configuração privada sem abrir o journal; cada ferramenta verifica novamente a configuração sob lock. |

Mudança em perfis ou limites faz as sessões antigas responderem `configuration_changed`, antes de acessar IMAP: abra novas tarefas para carregar a configuração. Atualizar apenas a senha de um perfil idêntico não exige reinício: cada conexão consulta Keychain novamente. Adicionar uma conta exige nova sessão para que seja reconhecida. Nunca reutilize um ID com outra identidade de conta; o histórico permanece associado ao ID.

O prazo de espera dos comandos locais não limita o tempo de digitação após adquirir o lock. Enquanto o cadastro ou um diálogo nativo do Keychain estiver pendente, chamadas podem expirar esperando; conclua/cancele o diálogo no terminal/macOS. O binding nativo do Keychain continua não cancelável por contexto.

Desconectar um cliente não encerra os demais. Cancelamentos passam ao handler; o lock só é liberado depois de seu retorno, nunca durante uma escrita. SIGINT/SIGTERM seguem o cancelamento existente; ao terminar o processo, o sistema libera o descritor e seu flock. Após morte forçada, a próxima operação recupera registros `running` como `uncertain`. Não há replay automático de efeito incerto; consulte status/reconciliação e preserve o ID. Não há lock permanente deixado por um processo morto.

## Atualização neste computador e aceite em duas tarefas

1. Aguarde operações de escrita terminarem e saia completamente do Codex para encerrar os processos da versão 0.1.0. Feche também qualquer `serve` iniciado manualmente. Um processo antigo ainda aberto mantém o lock vitalício; instalar o binário novo não altera processos já iniciados.
2. No terminal, compile e substitua o executável atomicamente:

   ```sh
   cd /Users/wkoch/Documents/GitHub/correio-mcp
   go test ./...
   mkdir -p "$HOME/.local/bin"
   go build -o "$HOME/.local/bin/correio-mcp.new" ./cmd/correio-mcp
   mv "$HOME/.local/bin/correio-mcp.new" "$HOME/.local/bin/correio-mcp"
   "$HOME/.local/bin/correio-mcp" version
   ```

   Resultado esperado: `correio-mcp 0.2.0`. Preserve o diretório de dados, configuração e item Keychain. Não há migração do journal nem recadastro. O macOS pode pedir autorização para o executável recompilado acessar o Keychain.
3. Reabra o Codex. Preserve a configuração existente: `command = "/Users/wkoch/.local/bin/correio-mcp"`, `args = ["serve"]`.
4. Abra duas tarefas e mantenha ambas abertas. Em cada uma, peça: “Use Correio MCP para consultar account_status da conta trabalho. Não leia nem altere mensagens.” Ambas devem carregar as ferramentas e retornar `connected=true`; compare TLS/capabilities. As chamadas podem ser atendidas em sequência.
5. Com ambas abertas, execute no terminal `"$HOME/.local/bin/correio-mcp" account check --id trabalho`. Deve concluir após eventual espera. Feche uma tarefa, abra uma terceira e repita o diagnóstico nela enquanto a outra permanece aberta.

Não é necessário testar escritas reais para este aceite. Testes automatizados de concorrência, replay, desconexão e queda usam somente dependências simuladas/dados sintéticos. Esta alteração não executou novo teste real de Expresso nem validou ainda as duas tarefas na instalação do usuário.

Configuração de aliases/pasta e reinicialização para rascunhos: [drafts.md](drafts.md).
