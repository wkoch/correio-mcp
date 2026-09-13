# MCP — P6/P7/P8

`internal/mcpserver.New` cria o servidor com configuração validada e um `Reader`; o adapter `*imap.Inspector` satisfaz essa interface. `Run` usa o transporte stdio oficial. A aplicação mantém a chave de cursores por sessão e cria adapters por operação, sob o lock exclusivo compartilhado entre processos. P10 compõe o executável, cadastro e journal privado; veja [instalação](setup.md).

SDK oficial fixado em `github.com/modelcontextprotocol/go-sdk v1.7.0` (Go mínimo 1.25.0, compatível com o módulo 1.25.4). Schemas são inferidos e validados por `github.com/google/jsonschema-go v0.4.3`, também usado pelo SDK. Versões transitivas e checksums estão em go.mod/go.sum. A atualização de x/sync e x/sys foi exigida pelo SDK; revisão de vulnerabilidades está prevista na P11.

## Ferramentas

| Nome | Argumentos | Dados retornados |
|---|---|---|
| `account_status` | `account_id` | diagnóstico TLS/login e capabilities anunciadas |
| `list_folders` | `account_id`, `cursor?`, `limit?` | pastas, delimitadores, seleção e próxima página |
| `search_messages` | `account_id`, `folder`, filtros opcionais `since`, `before`, `from`, `to`, `subject`, `flags`, `not_flags`, `cursor`, `limit` | referências e cabeçalhos, sem corpo |
| `get_message` | `account_id`, `reference`, `body_limit?` | uma apresentação textual, anexos como metadados e truncamento |

`reference` contém `account_id`, `folder`, `uid_validity` e `uid`. A conta externa deve coincidir com a referência. Datas são dias de INTERNALDATE: início inclusivo, fim exclusivo, YYYY-MM-DD. Conta é um identificador local, nunca host/usuário/senha enviados pelo chat. Nenhuma ferramenta recebe senha.

As quatro ferramentas de leitura anunciam `readOnlyHint=true`. P7 adiciona duas ferramentas de escrita quando o backend implementa Writer, conforme docs/writes.md; elas anunciam readOnlyHint=false. Schemas rejeitam campos extras e publicam os tetos da configuração. Zero ou omissão de limite usa o padrão configurado; valores negativos ou maiores que o teto são rejeitados. Strings, datas, flags e referências recebem validação antes da chamada ao adapter. O teto de argumentos é 16 KiB após o SDK decodificar a requisição. Até quatro handlers executam simultaneamente por servidor; o tempo de espera e execução tem prazo de 30 segundos. O adapter conserva seu timeout e exclusão por conta. Chamadas síncronas ao Keychain ainda podem aguardar interação nativa, conforme docs/credentials.md.

## Resultados e erros

Resultados têm `structuredContent` e uma cópia JSON em `content` para clientes sem suporte a conteúdo estruturado. Sucesso retorna `{"data": ...}`; falha retorna `{"error":{"code":"...","message":"..."}}` com `isError=true`. O schema exige exatamente um dos dois campos. A saída é validada antes do envio.

Códigos: `invalid_input`, `account_not_found`, `invalid_cursor`, `stale_reference`, `message_not_found`, `invalid_mime`, `read_limit`, `authentication_failed`, `tls_failed`, `credentials_unavailable`, `canceled`, `timeout`, `read_failed`, `internal_error`. Ferramenta desconhecida é erro do protocolo, tratado pelo SDK. Cancelamento pode ser observado pelo cliente como erro local de contexto, em vez de resultado de ferramenta.

O registro usa `Server.AddTool` de baixo nível para substituir detalhes de erros de schema por mensagens estáticas. Validação de entrada e saída permanece explícita. Erros do backend não são reproduzidos; nenhum logger de protocolo é instalado, e diagnósticos internos do SDK são descartados para evitar eco de dados do cliente. stdout fica reservado ao protocolo. Instruções do servidor identificam conteúdo de e-mail e metadados como dados não confiáveis; não autorizam ações.

O SDK gerencia negociação, lifecycle, transporte, cancelamento e erros JSON-RPC. O limite de argumentos não é um limite de alocação do transporte: o SDK decodifica a mensagem antes do handler. Revisão de limites de requisição e diagnósticos operacionais permanece na P11. Este servidor é local stdio, sem endpoint HTTP ou autenticação remota; o processo cliente autorizado pelo usuário acessa as contas configuradas.

## Evidência

RED observado com `New`/`Run` ausentes; depois schema não publicava o limite configurado. GREEN: cliente oficial inicia subprocesso de teste, negocia initialize, lista exatamente quatro ferramentas, chama todas, verifica schemas/resultados, limites, entradas inválidas, campos de senha rejeitados, falhas redigidas, ferramenta desconhecida, stdout compatível e stderr vazio. Fechamento por EOF termina o subprocesso normalmente. Cancelamento é testado por cliente SDK e transporte em memória, com confirmação de chegada ao backend. O subprocesso usa o mesmo `Run` de produção com backend sintético; não substitui aceite com IMAP real.

`go test -race ./...`, `go vet ./...` e `go build ./...` aprovados. Aviso conhecido do linker Apple LC_DYSYMTAB permanece sem falha. Não houve acesso ao Keychain real ou ao Expresso.

## Escritas da P7

Com `*imap.Inspector`, também são anunciadas `create_folder` (account_id, folder, operation_id) e `set_flags` (account_id, operation_id, references, add/remove). Schemas limitam lote e flags; o mesmo semáforo e prazo dos handlers de leitura são aplicados. CREATE anuncia destructiveHint=false; alteração de flags anuncia destructiveHint=true. Resultados por operação/item são descritos em docs/writes.md. P8 usa journal obrigatório para o adapter real. Erros incluem operation_conflict, journal_required, journal_unavailable e operation_uncertain; replay durável e limites estão em docs/journal.md. O teste original de quatro ferramentas usa backend de leitura; um segundo subprocesso valida as seis com backend de escrita sintético.

## Planejamento e status — P8

Backends que implementam Planner também anunciam `plan_moves` e `operation_status`, totalizando oito ferramentas na P8. Planejar grava um plano local imutável de 15 minutos, sem rede; anuncia readOnlyHint=false e destructiveHint=false. Status é leitura histórica e aceita exatamente um identificador de operação ou plano. P9a adiciona `apply_moves` via interface Mover, totalizando nove ferramentas com Inspector; P9d adiciona `undo_moves`. O teste de subprocessos cria um plano e consulta seu estado após reiniciar o servidor. A CLI deve abrir um journal privado e passar a instância em imap.Options.Journal; escritas recusam ausência do store.

## Aplicação de movimentos — P9a/P9b

`apply_moves(account_id, plan_id)` anuncia readOnlyHint=false e destructiveHint=true. Somente executa o plano persistido; rejeita campos extras e não aceita destinos substitutos. Exige autorização explícita após revisão do plano. Retorna operation_id e itens com referência original, status, código e referência de destino quando houver mapeamento COPYUID validado. Inspecionar todos os itens: falha parcial ou incerteza pode vir em data. A referência de destino não garante presença atual; confira status e código. Falhas anteriores à escrita deixam itens not_attempted e detalhes estáticos em operation_status. Veja [movimentos](moves.md) para limites e recuperação.

O mesmo apply_moves usa MOVE nativo quando anunciado, ou fallback UIDPLUS com COPYUID verificado e checkpoints antes de cada escrita. Não há nova ferramenta ou argumento para escolher protocolo. Servidor sem essas extensões é recusado; resultados incertos podem ser consultados com reconcile_moves; nenhuma etapa é retomada automaticamente.

## Reconciliação — P9c

Backends Reconciler expõem reconcile_moves(account_id, plan_id), totalizando dez ferramentas na P9c. A anotação é readOnlyHint=true. Retorna observações atuais das referências e checked_at, sem mudar o journal nem repetir escritas. Planos não executados são recusados. Veja [estados e limitações](moves.md).

## Undo — P9d

Backends Undoer expõem `undo_moves(account_id, operation_id)`, totalizando onze ferramentas com Inspector. Recebe ID do plano original; readOnlyHint=false e destructiveHint=true. Requer autorização explícita para reversão. Retorna MovesResult com ID separado da compensação, resultados por item e novas referências verificáveis. Falha parcial é devolvida em data; inspecionar todos os itens. Somente movimentos confirmados são elegíveis. Replay preserva resultados sem nova escrita; operation_status aceita o ID retornado. Veja [condições e limites](moves.md).

## Executável — P10

`correio-mcp serve` carrega configuração privada e inicia Run sem abrir o journal. O reader da CLI envolve as onze ferramentas: espera cancelável pelo lock, recarga do journal/configuração, chamada completa e fechamento. Perfis/limites alterados exigem reinício da sessão (`configuration_changed`). O lock permanece exclusivo durante todos os efeitos e checkpoints; veja o contrato de múltiplas sessões em [instalação](setup.md). O cadastro é exclusivamente local. Teste usa o binário compilado, cliente oficial, onze ferramentas e planejamento/status após reinício, sem chamar Keychain ou IMAP real. A CLI também oferece version e diagnóstico de conta; detalhes em [instalação](setup.md).

## Rascunhos

Cinco ferramentas adicionais (`draft_settings`, `plan_draft`, `apply_draft`,
`get_draft`, `reconcile_draft`): contratos, exemplos e limitações em [drafts.md](drafts.md).
Total atual do backend completo: 16 ferramentas. Nenhuma envia mensagens.
