# Aceite real — P12

Estado em 2026-09-12: Keychain nativo, conexão Expresso e diagnóstico MCP stdio aprovados. Leitura e ciclo de flags/MOVE/undo aprovados nas duas pastas autorizadas.
Binário 0.1.0 instalado em `/Users/wkoch/.local/bin/correio-mcp`.
Cadastro local realizado pelo usuário. Cliente de diagnóstico stdio validado; isso não configura automaticamente o cliente MCP do usuário.

## Evidência nativa

Executado com Go 1.25.13 em macOS arm64:

```sh
CORREIO_KEYCHAIN_TEST=1 go test -tags keychain_integration ./internal/credentials \
  -run '^TestRealKeychainTemporaryItem$' -count=1 -v -timeout=60s
```

PASS: item de ID aleatório inicialmente ausente, segredo sintético criado,
lido, atualizado, relido, removido e ausência final confirmada. Não houve
leitura de credencial existente. Isso valida o adapter nativo, não autenticação
Expresso nem todos os estados de bloqueio/negação do macOS.

## Cadastro pelo usuário

No Terminal, substituir login e e-mail pelos valores reais:

```sh
/Users/wkoch/.local/bin/correio-mcp account add \
  --id trabalho --host expresso.pr.gov.br --port 993 \
  --username LOGIN_EXPLICITO --email SEU_EMAIL
```

Confirmar host e login do provedor. Digitar senha somente no prompt local sem
eco. Não enviar senha ao chat. Após cadastro, diagnóstico sem leitura de mensagens:

```sh
/Users/wkoch/.local/bin/correio-mcp account check --id trabalho
```

## Integração e leitura

Configurar cliente MCP com comando absoluto acima e argumento `serve`, conforme
[setup.md](setup.md). Parar outras instâncias antes de executar account check;
o diretório de dados tem lock exclusivo. Confirmar initialize, onze ferramentas
e account_status. Consultar list_folders; selecionar pasta e poucas mensagens
explicitamente destinadas ao teste. Conferir search_messages/get_message,
referências completas, caracteres e preservação de flags de leitura.

## Escritas isoladas

Antes de executar, combinar pasta temporária, mensagens sintéticas e operações
com usuário. Preparar mensagens pelo cliente de e-mail: servidor MCP não envia
e-mail nem oferece APPEND. Registrar referências obtidas na consulta atual.

1. Conferir capabilities reais e suporte seguro a MOVE/UIDPLUS.
2. Criar destino temporário com operation_id próprio; consultar resultado.
3. Alterar flag permitida apenas nas mensagens sintéticas e restaurá-la.
4. Criar plan_moves, revisar itens/destinos e validade; aplicar plano autorizado.
5. Conferir resultados, referências de destino, origem e operation_status.
6. Executar undo_moves no lote autorizado; conferir novas referências e estado.
7. Em resultado incerto, usar reconcile_moves, sem repetir com novo ID.

Não usar EXPUNGE geral. Limpeza final de mensagens/pastas pelo usuário no cliente
de e-mail; excluir permanentemente e remover pastas estão fora do escopo MCP.
Manter journal privado fora do Git. Registrar no histórico apenas resultados
redigidos, versão, data, capacidades e limitações; nunca corpos, endereços reais,
referências operacionais ou senhas.

P12 só conclui após leitura real, escrita isolada e integração no cliente
efetivamente executadas. Nenhuma dessas verificações é presumida pelo PASS nativo.

## Evidência Expresso e MCP stdio — 2026-09-12

Após usuário confirmar cadastro, account check retornou connected=true com
TLS 1.3 e extensões MOVE/UIDPLUS anunciadas. Nenhuma senha foi recebida pelo
chat. Capabilities anunciadas não provam execução correta de movimentações.

Cliente de diagnóstico JSON-RPC iniciou binário instalado via subprocesso:
initialize negociou 2025-03-26, servidor correio-mcp 0.1.0; tools/list expôs
onze ferramentas. account_status retornou conexão ativa; list_folders retornou
19 pastas sem erro. Processo encerrou com código 0 e stderr vazio. Nomes de
pastas e dados operacionais não foram registrados neste documento.

Naquele diagnóstico inicial não foram executadas leituras de mensagens ou mutações; execução posterior registrada abaixo. Integração persistente no cliente do usuário ainda pendente.

## Aceite autorizado de leitura e mutações — 2026-09-12

Usuário autorizou alterações em duas pastas existentes em substituição ao
roteiro de mensagens sintéticas. Teste limitado a uma mensagem por pasta para
leitura e uma mensagem de uma delas para mutações. Nomes, referências, conteúdo
real e IDs operacionais não são registrados no Git.

search_messages e get_message via MCP passaram nas duas pastas, corpo limitado
a 1 KiB. Nova pesquisa confirmou mesma referência e flags preservadas.
Na mensagem escolhida sem Deleted/Draft, set_flags alternou e restaurou Flagged;
ambos retornaram succeeded. Plano revisado com exatamente um item e destino na
outra pasta; apply_moves e undo_moves retornaram succeeded. Mensagem retornou
à pasta original com novo UID. Conferência comparou cabeçalhos, trecho de corpo
lido, metadados de anexos e flags (exceto Recent, transitória): iguais.
Repetir undo retornou resultado idêntico, sem nova movimentação.

Não foi comparado corpo integral nem conteúdo binário de anexos. Criação de
pasta, fallback UIDPLUS real e falhas de rede reais não foram testados neste
aceite; têm cobertura sintética. Nenhuma exclusão permanente ou EXPUNGE geral
foi solicitado. Journal operacional permanece privado no diretório da aplicação.
Configuração persistente Codex instalada e conferida em 2026-09-12: correio habilitado, stdio, caminho absoluto e serve. Pendente: confirmar ferramentas em nova sessão do cliente; não disponíveis na sessão que efetuou cadastro.
