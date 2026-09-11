# Pastas e flags — P7

O adapter compartilhado oferece `CreateFolder` e `SetFlags`. O servidor MCP registra `create_folder` e `set_flags` quando o backend também implementa `Writer`; `*imap.Inspector` implementa leitura e escrita. Backends somente de leitura continuam anunciando quatro ferramentas. Senha, servidor e login não são argumentos MCP.

## Criação de pasta

Entrada: `account_id`, `folder`, `operation_id`. Nome não vazio, sem controles, até 1.024 bytes; operation_id tem 1–64 letras/dígitos ASCII, hífen ou sublinhado, começando com letra/dígito. Um LIST limitado a 10.000 nomes/1 MiB verifica existência por igualdade exata; nomes com curingas não são usados como padrões. Se ausente, envia CREATE e verifica novamente. Corrida com outro criador pode retornar `already_exists` após rejeição de CREATE e confirmação de existência.

Status: `created`, `already_exists`, `failed`, `uncertain`. Uma resposta perdida após CREATE não vira sucesso presumido nem repetição automática. Existência não garante que a pasta seja selecionável: consulte list_folders para seus atributos. Nomes e hierarquias são interpretados pelo servidor; não há promessa de normalização ou rollback de pais criados pelo provedor.

## Alteração de flags

Entrada: `account_id`, `operation_id`, `references`, `add?`, `remove?`. Cada referência contém conta, pasta, UIDVALIDITY e UID. Aceita até 200 referências distintas (pelo MCP, respeita também o teto de lote configurado em `max_move_messages`). Rejeita listas vazias de mudanças, flags repetidas/conflitantes, identidades inválidas ou de outra conta.

Somente `\Seen`, `\Answered`, `\Flagged` e `\Draft` podem ser adicionadas/removidas. `\Deleted`, `\Recent` e keywords personalizadas não são alteradas. Antes de cada mensagem, SELECT confirma UIDVALIDITY; PERMANENTFLAGS deve anunciar explicitamente as flags pedidas. Ausência de anúncio é rejeitada conservadoramente. UID FETCH confirma existência e exige resposta FLAGS, inclusive quando vazia.

Escreve apenas diferenças necessárias via `UID STORE +FLAGS.SILENT` e `-FLAGS.SILENT`, sem substituição do conjunto completo. Um novo UID FETCH verifica o estado desejado. Não usa CLOSE, EXPUNGE, MOVE ou COPY. As flags não pedidas são preservadas pelos comandos incrementais, inclusive Deleted/keywords e mensagens fora do lote. Outros clientes podem modificar flags ao mesmo tempo; a verificação é uma observação após a escrita, não transação ou bloqueio remoto.

Resultado contém `operation_id` e `items` na ordem pedida, com referência, status, código estático e últimas flags observadas. Status: `succeeded`, `unchanged`, `failed`, `uncertain`, `not_attempted`. Um lote pode conter sucesso, falha de identidade e itens não executados. Falha após iniciar STORE é conservadoramente incerta, inclusive quando a primeira mudança pode ter sido aplicada e a segunda falha. Em falha de conexão, itens restantes não são executados. Resultado verificado permanece válido como observação mesmo se LOGOUT falhar.

No MCP, um resultado parcial/incerto é conteúdo estruturado de ferramenta; o consumidor precisa examinar cada status, mesmo se `isError=false`. Falhas de validação, configuração ou conexão antes de obter resultados usam o envelope de erro descrito em docs/mcp.md.

## Proteção contra repetição nesta etapa

P7 mantém até 1.024 operações em memória por instância do adapter, sem descarte automático. Reserva a chave conta/operation_id antes de conectar. Repetição com os mesmos argumentos espera a execução em andamento ou devolve uma cópia do resultado original; argumentos/perfil diferentes retornam `operation_conflict`, inclusive entre tipos de operação. O resultado é uma observação histórica, não uma nova consulta. Ao atingir o teto, novas escritas retornam `operation_limit`.

Essa proteção **não sobrevive ao reinício** e não é journal durável. Não reinicie para contornar o teto nem use novo ID para repetir um resultado incerto sem reconciliação. P8 implementará persistência, status e recuperação. Capabilities MOVE/UIDPLUS não são necessárias para CREATE/STORE básicos; garantias de move permanecem na P9. O cadastro e uso real continuam pendentes; P7 só executou dados sintéticos.

## Evidência de TDD

RED: métodos/tipos de escrita ausentes; MCP ainda anunciava quatro ferramentas; resposta FETCH sem FLAGS foi inicialmente aceita. GREEN: criação Unicode/existência/verificação, perda de resposta, geração obsoleta, mensagem ausente, flags permitidas/PERMANENTFLAGS, nenhuma escrita sem FLAGS, preservação de Deleted/keyword, no-op, lote parcial, oito chamadas concorrentes com uma escrita, conflito de ID, replay isolado de mutações no resultado e falha de LOGOUT após verificação. Servidor TLS sintético rejeita comandos não previstos e UID fora do alvo. Cliente MCP oficial em subprocesso testa descoberta/anotações, chamadas e entradas inválidas de escrita com backend sintético.

`go test -race ./...`, `go vet ./...` e `go build ./...` aprovados. Aviso LC_DYSYMTAB do linker Apple permanece. Nenhum acesso real a Keychain/Expresso, publicação ou journal operacional criado.
