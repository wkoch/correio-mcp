# Aceite real — P12

Estado em 2026-09-12: Keychain nativo aprovado; Expresso ainda não acessado.
Binário 0.1.0 instalado em `/Users/wkoch/.local/bin/correio-mcp`.
Perfil padrão ainda não cadastrado. A instalação local não configura o cliente MCP.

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
