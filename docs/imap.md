# Conexão e diagnóstico IMAP

A P3 implementa `internal/imap.Inspector.Inspect`, que recebe um perfil validado e devolve um diagnóstico estruturado de conexão autenticada. Ainda não há CLI ou ferramenta MCP para chamá-lo. O diagnóstico é uma observação pontual: a conexão já foi encerrada quando a função retorna.

## Conexão e isolamento

- TLS implícito obrigatório, mínimo TLS 1.2, com validação da cadeia do certificado e do hostname. O adapter usa as autoridades confiáveis do sistema; sua API pública não oferece configuração para ignorar certificados.
- O login explícito do perfil é preservado. A senha vem de `SecretStore`, permanece fora dos parâmetros do diagnóstico e não é registrada. O buffer retornado pelo store é apagado após uso; a biblioteca IMAP exige uma conversão para string, cuja limpeza completa em memória não é garantida pelo runtime.
- Um `Inspector` compartilhado pelos handlers permite uma operação por conta e progresso independente entre contas. A fila de espera respeita cancelamento; registros de coordenação são removidos quando não há operações em execução ou esperando. Instâncias diferentes não compartilham essa coordenação.
- O orçamento padrão é 30 segundos para fila e rede, reduzido por um deadline anterior do chamador. Cancelamento fecha o socket, interrompendo handshake, greeting ou comando em andamento. A saída encerra o cliente e sua goroutine de leitura. O diagnóstico bem-sucedido inclui LOGOUT; não há SELECT, CLOSE de mailbox, EXPUNGE nem escrita de mensagens.
- O acesso síncrono ao Keychain pode precisar de diálogo local e não pode ser interrompido por contexto Go. Depois do retorno, o adapter verifica cancelamento antes de iniciar a rede.

Capabilities são consultadas antes e depois do login. O resultado é ordenado e informa MOVE/UIDPLUS apenas quando explicitamente anunciados, sem prometer movimentação segura. Um servidor PREAUTH é rejeitado nesta implementação de autenticação explícita, assim como LOGINDISABLED. Ausência de IMAP4rev1/IMAP4rev2 é erro de protocolo.

Erros reconhecíveis distinguem TLS, conexão, autenticação, protocolo, credencial, cancelamento e timeout. Texto bruto de resposta do servidor não é incluído nos erros retornados nem registrado em stdout/stderr. O modo de debug de protocolo fica desativado desde a construção do cliente.

## Dependências e decisão

Foi avaliada a versão estável `github.com/emersion/go-imap v1.2.1`. Seu construtor inicia leitura usando um logger padrão antes de disponibilizar a troca de logger, o que conflita com a exigência de não registrar respostas brutas desde o greeting.

A versão fixada é **`github.com/emersion/go-imap/v2 v2.0.0-beta.8`**, que permite construir o cliente sem debug de protocolo. É uma versão de pré-lançamento, decisão que altera a preferência inicial por uma biblioteca estável. Não atualizar automaticamente; reavaliar a estabilidade e vulnerabilidades na P11. As APIs necessárias de conexão, LOGIN, CAPABILITY e LOGOUT passaram nos testes locais com Go 1.25.4. Ver [código v1 avaliado](https://github.com/emersion/go-imap/blob/v1.2.1/client/client.go) e [código v2 adotado](https://github.com/emersion/go-imap/blob/v2.0.0-beta.8/imapclient/client.go).

Dependências transitivas fixadas: `go-message v0.18.2` e `go-sasl v0.0.0-20241020182733-b788ff22d5a6`. Parsing MIME da aplicação permanece para P5. `go.sum` registra os checksums.

## Evidência e limites

Os testes iniciam um servidor IMAP de roteiro em `127.0.0.1`, com certificado gerado em memória, senha sintética e o cliente real da biblioteca. Exercitam login, capabilities após autenticação, extensões ausentes, certificado não confiável, hostname incorreto, desconexão, resposta negativa redigida, protocolo inválido, timeout no handshake/greeting/login, cancelamento e concorrência por conta. Um subprocesso de teste verifica que greeting malformado não aparece em stdout/stderr.

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

É necessário permitir a abertura de portas locais para os testes. Nenhum teste desta etapa acessa o Keychain real ou o Expresso. Leitura de corpos MIME permanece para P5; movimentação e recuperação permanecem para P7–P9. A verificação de vulnerabilidades da cadeia de dependências ainda está prevista para P11.


## P4 — pastas e pesquisa

`Inspector.ListFolders` e `Inspector.SearchMessages` reutilizam autenticação, TLS, exclusão por conta, timeout e fechamento da P3. Ainda são APIs internas; CLI e ferramentas MCP permanecem pendentes.

- `LIST` preserva nome Unicode decodificado, delimitador (vazio para NIL), atributos e indicação de pasta selecionável. Ordenação por nome. Como LIST básico não oferece paginação no servidor, cada chamada lê novamente a lista, com teto de 10.000 pastas e 1 MiB de nomes/atributos; mudanças no conjunto invalidam o cursor.
- Pesquisa seleciona a pasta com `EXAMINE`, executa `UID SEARCH` e `UID FETCH` apenas de UID, ENVELOPE e FLAGS. Não solicita corpos, não altera flags e não executa CLOSE/EXPUNGE. BODY.PEEK será usado para corpos na P5.
- Filtros combinados por AND: remetente, destinatário, assunto, flags presentes/ausentes e intervalo de INTERNALDATE. Datas `YYYY-MM-DD`: início inclusivo e fim exclusivo, granularidade de dia do servidor. Cabeçalhos retornados incluem assunto, Message-ID, From, To e Date do ENVELOPE; Date do cabeçalho não é a data usada pelo filtro.
- Página padrão 50, teto 200; chamadas internas aceitam limite explícito. A camada MCP deverá aplicar também os limites inferiores configurados pelo usuário. Pesquisa percorre janelas de até 4.096 UIDs, valida os intervalos retornados antes de expandi-los e busca cabeçalhos somente da página. Mailboxes muito esparsas podem atingir o timeout; nesse caso nenhum resultado parcial é apresentado como sucesso.
- Cursores autenticados por HMAC, limitados a 2 KiB e vinculados ao perfil completo e à consulta. A chave fica apenas na instância do adapter: reinício ou troca de instância invalida cursores. Na pesquisa, UIDVALIDITY precisa permanecer igual; UIDNEXT ausente ou inválido impede a leitura segura. O teto de UID é fixado na primeira página para não incorporar mensagens novas durante a navegação.
- A paginação não é um snapshot transacional: exclusões e mudanças de flags externas podem alterar resultados, produzir página curta ou vazia. UIDs já percorridos não são repetidos; mensagens removidas entre SEARCH e FETCH são omitidas. Nomes de pasta são usados exatamente como informados.
- Limites de página/janela não são uma garantia absoluta de memória contra um servidor malicioso: a biblioteca decodifica ENVELOPE e respostas de protocolo antes da validação da aplicação. Revisão adicional de parsing e limites permanece na P5/P11. Erros de comando são genéricos, sem eco do texto do servidor.

Evidência: RED observado com ListFolders/SearchMessages e contratos ausentes. GREEN em servidor TLS sintético com Unicode, delimitador NIL, Noselect, páginas sucessivas, respostas vazias/inválidas, filtros no protocolo, referências entre pastas, flags preservadas e cursores adulterados, de outra conta/consulta ou com UIDVALIDITY alterado. Testes completos com race, vet e build aprovados. O aviso conhecido LC_DYSYMTAB do linker Apple continua sem falha. Nenhum acesso ao Keychain real ou ao Expresso.
