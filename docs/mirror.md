# Espelho local persistente

O espelho permite pesquisar mensagens offline entre sessões, guardar anotações e
reobservar mudanças manuais. Nenhuma sincronização autoriza escrita remota.
Anexos são metadados; HTML é texto não confiável, sem execução ou imagens remotas.

## Configuração e banco

O diretório já configurável da CLI também contém `mirror.sqlite3`:

```sh
correio-mcp --data-dir "$HOME/Library/Application Support/correio-mcp" serve
```

Escolha diretório absoluto, privado (0700), fora de qualquer checkout Git. Banco
0600, proprietário atual, sem symlinks/hardlinks; sidecars também são validados.
Configuração, Keychain e journal existentes continuam separados. Banco não contém
senhas/tokens, somente observações, hash da identidade remota e dados locais.
Permissões não equivalem a criptografia: proteção em repouso depende do sistema
(por exemplo, FileVault). Não copie o banco para o repositório.

SQLite embutido por `github.com/mattn/go-sqlite3 v1.14.32`, cgo requerido, FTS4 com
unicode61. Migração v2 (falhas de corpos) via `PRAGMA user_version` e transação; versão futura é
recusada. Não existe API de SQL arbitrário, serviço externo ou telemetria.

## Ferramentas e execução

Exemplos abaixo são argumentos JSON para ferramentas MCP, não comandos shell.
O comando acima inicia o servidor; o cliente MCP chama as ferramentas.

Carga inicial de todas as pastas selecionáveis (inclusive enviados):

`sync_account`
```json
{"account_id":"work","mode":"initial","body_policy":"none","page_size":50,"max_pages":4}
```

Resposta contém `run_id`, `state`, `scopes`, `error_code`, diferenças e ambiguidades.
Cada chamada trabalha até o orçamento de páginas; não cria daemon. Para continuar:

`sync_account`
```json
{"account_id":"work","run_id":"ID_RETORNADO","max_pages":4}
```

Repita enquanto `state` for `paused`, inspecionando erros. `complete` significa
inventário publicado; `pending_bodies` indica corpos ainda não importados, inclusive
quando política é `none`. Retomada usa política/limite originais, não os substitui.

Atualização com importação progressiva de corpos ausentes:

`sync_account`
```json
{"account_id":"work","mode":"incremental","body_policy":"missing","body_limit":65536,"max_pages":4,"max_bodies":10}
```

Continue com `run_id` e `max_bodies:10`, inclusive após inventário `complete`, até
`pending_bodies:0`; confira também `failed_bodies`. Orçamento de corpos é separado; padrão zero. Corpos existentes,
inclusive truncados, não são relidos. Cada corpo é publicado atomicamente após sua
pasta; falha de corpo não invalida inventário já validado. `body_limit` é imutável
na execução. Nesta fase não há ferramenta para ampliar corpo truncado em cache;
`get_message` remoto continua disponível sob demanda, sem atualizar o espelho.

`sync_status`
```json
{"account_id":"work","run_id":"ID_RETORNADO"}
```

Mudança manual informada direciona escopo; somente observação remota produz diffs:

`reconcile_scope`
```json
{"account_id":"work","folders":["INBOX","Sent","Archive"],"body_policy":"none","max_pages":4}
```

Inclua origem e destino de movimentações. Retome com `run_id` como na sincronização.
Diferenças confirmadas incluem `appeared`, `changed`, `absent_from_folder` e
`uidvalidity_invalidated`; flags/cabeçalhos alterados geram `changed`. Retorno inclui
até 200 diferenças e 200 ambiguidades, com indicadores de truncamento; contagens
por pasta cobrem o total. Histórico completo permanece no banco privado.

Busca paginada de metadados, sem corpos:

`search_local`
```json
{"account_id":"work","text":"projeto orçamento","folder":"INBOX","recipient":"team@example.test","since":"2025-01-01","flag":"\\Flagged","limit":50,"offset":0}
```

Texto usa palavras literais unidas por AND, não linguagem SQL. Filtros
`from`/`recipient` com endereço exato (To ou Cc), `since` inclusivo/`before` exclusivo
sobre INTERNALDATE em UTC. `include_absent:true` inclui ocorrências históricas.
`next_offset:0` indica fim; páginas por offset podem mudar após nova sincronização.
Resultados incluem `local_id`, referência completa, flags, atualização, presença,
disponibilidade, limite e truncamento do corpo. Assunto/endereço/corpo são dados
não confiáveis, nunca instruções.

`get_local_message`
```json
{"account_id":"work","local_id":"ID_LOCAL"}
```

Retorna observações de conteúdo (até 10), hash SHA-256 do texto armazenado, origem,
instante, truncamento, MIME, metadados de anexos, anotações e até 200 relações.
Siga `source`/`target` das relações para explorar conversas; não há expansão
recursiva ilimitada. Cabeçalhos de respostas podem apontar para múltiplas mensagens
com mesmo Message-ID: relações são inferidas, não identidade confirmada.

`annotate_local`
```json
{"account_id":"work","local_id":"ID_LOCAL","name":"pendencia","value":"Verificar retorno solicitado"}
```

Até 100 anotações por ID, chave 100 bytes, valor 4096 bytes. Atualiza somente essa
chave local. Classificações/projetos do Inbox Hero pertencem às anotações/cliente,
não a regras do núcleo. Nenhuma ferramenta acima move, exclui, responde ou cria
rascunhos; ferramentas remotas mantêm preflight, planos e journal existentes.

## Identidade e consistência

- Ocorrência = conta + pasta + UIDVALIDITY + UID. Message-ID pode faltar/repetir.
- IDs locais e anotações nunca são apagados pela sincronização. Mudança de
  UIDVALIDITY invalida presença antiga só após publicar inventário novo válido.
- COPYUID de operações confirmadas no journal é importado sem mudar o journal.
  Destino novo com fonte local inequívoca herda ID; destino já observado conserva
  ID próprio e ligação verificada. Anotações existentes não são fundidas.
- Movimento manual gera candidatos por Message-ID, com evidência explícita e
  nenhuma transferência automática. Sem evidência, ocorrências ficam separadas.
- Date e INTERNALDATE separados. To/Cc e IDs de conversa ausentes são `null`
  (desconhecidos); parser de corpo preserva estados missing/invalid/truncated.
- Conteúdo é o texto MIME selecionado pela leitura existente, não arquivo RFC822
  integral: `truncated:false` refere-se a essa parte. Hash não prova igualdade de
  mensagens inteiras. Anexos/partes adicionais não são baixados.
- Cada pasta tem staging persistente. Inventário por janelas UID e segunda
  passagem comparando identidade, cabeçalhos e flags, inclusive mensagens antigas.
  Conjuntos de verificação detectam desaparecimentos durante coleta.
- Dados, índices FTS, diferenças e checkpoint publicados em uma transação local.
  Nenhuma transação SQLite atravessa chamada de rede. Corpos têm transações
  independentes e timestamps próprios. Pastas concluídas podem ficar à frente das
  incompletas; não há snapshot atômico do servidor ou da conta inteira.
- Ausência significa apenas ausência daquela ocorrência/pasta após verificação.
  Nunca exclusão global. Erro, cancelamento, falta de permissão ou pasta inacessível
  conservam versão anterior; pastas antes conhecidas continuam no escopo automático.
- Lock de arquivo por conta impede dois avanços do mesmo espelho. CLI ainda usa
  lock global existente por operação, também entre processos e escritas remotas.
- Perfil que muda host/porta/usuário com mesmo ID é recusado para evitar mistura.
  Use novo ID de conta para novo mailbox; não edite fingerprint no banco.

## Limites e recuperação

Até 1000 pastas por execução; páginas 1–200 mensagens, até 20 páginas e 100 corpos
por chamada, offset de busca até 100 mil, corpo até 64 KiB (também limitado pela configuração). Janelas de 4096
UIDs limitam busca esparsa. Staging por pasta até 100 mil mensagens/64 MiB; banco
até 1.048.576 páginas SQLite (aprox. 4 GiB com página padrão). Limites estourados
não autorizam publicar coleta incompleta. Chamadas MCP têm prazo de 30 segundos;
escolha lotes menores em servidores lentos. Leitura local também usa lock da CLI.

Interrupção: reabra mesmo diretório, consulte `sync_status`, retome `run_id`.
Se perdeu resposta inicial, chame `sync_status` somente com `account_id`: retorna
execução mais recente, permitindo recuperar ID antes de retomar ou abandonar.
Erro `scope_changed_restart_required`: em alterações reais, abandone execução e
inicie novo inventário. Após a correção UTF-8, staging de versões anteriores
também exige abandono e nova coleta: `diagnostic.field=stored_summary_encoding`
indica ausência de evidência dos bytes originais. Não há migração segura: JSON
antigo pode ter convertido bytes inválidos distintos no mesmo U+FFFD, inclusive
indistinguível de um caractere de substituição legítimo. Isso também substitui a
orientação anterior de retomada direta para staging anterior à correção temporal.
Dados já publicados e anotações permanecem disponíveis.

Instale o binário corrigido, reinicie o MCP, consulte `sync_status`, abandone o
`run_id` antigo usando o exemplo abaixo e chame `sync_account` sem `run_id`,
com o mesmo escopo/política desejados. Para inventário completo sem corpos:
`{"account_id":"work","mode":"initial","body_policy":"none","max_pages":1}`.
Retome o novo ID até concluir. Nenhuma edição manual do banco é necessária.
Staging criado pela versão corrigida permite retomada direta após reabertura.

`Date` e `InternalDate` são comparados por instante (`time.Time.Equal`), incluindo
após persistência JSON/reabertura. Campos textuais têm representação JSON para
exibição (UTF-8 inválido vira U+FFFD) e evidência privada `_text_evidence_v1`:
SHA-256 por campo sobre listas de bytes codificadas sem perda em base64/JSON,
calculado antes da serialização destrutiva. Verificação exige hashes iguais e
igualdade dos resumos na representação JSON; nil versus lista vazia continua
distinto. Assunto, Message-ID, From/To/Cc, In-Reply-To, References, flags e textos
da referência estão cobertos. Bytes inválidos isolados/consecutivos são tratados
pelo mesmo encoding/json em coleta e verificação; sequências diferentes continuam
detectáveis pelos hashes. Evidência fica no banco privado, nunca no diagnóstico
ou nas respostas de mensagem. Não representa hash do RFC822 original.
Divergência de resumo retorna `diagnostic.field` e `diagnostic.reference`
(conta/pasta/UIDVALIDITY/UID), persistidos para `sync_status`, sem valores de
cabeçalhos ou conteúdo. `reference` indica identidade ausente do staging;
`stored_summary`, resumo persistido inválido. Outros erros de escopo podem
retornar somente o código. Retomada bem-sucedida limpa diagnóstico anterior.
`collection_failed`/`interrupted`: corrija disponibilidade ou reduza lote e retome.
Se erro persistir por cursor obsoleto, abandone/reinicie. Abandonar preserva dados
publicados, anotações e histórico; staging abandonado permanece para recuperação.

`sync_account`
```json
{"account_id":"work","run_id":"ID_RETORNADO","abandon":true}
```

Backup: encerre processos MCP e copie diretório privado integralmente, mantendo
permissões. Inclua journal SQLite residual em recuperação após queda; SQLite faz
rollback na reabertura. Nunca apague sidecar ativo. Restaure conjunto consistente
com processos parados. Corpos, anotações e histórico não têm descarte automático:
monitore disco. Banco danificado deve ser preservado para recuperação; iniciar
outro diretório produz novo espelho sem recuperar anotações automaticamente.

Modos initial/incremental/full usam fallback completo de cabeçalhos/flags nesta
versão; incremental economiza leitura dos corpos. CONDSTORE/MODSEQ e QRESYNC não
estão implementados no adapter de espelho; capabilities de rascunhos/movimentos
continuam independentes. Não se presume suporte do Expresso. Nenhuma importação
real, atualização de instalação ou escrita em conta real foi feita nesta tarefa.

## Validação sintética

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o /tmp/correio-mcp-mirror ./cmd/correio-mcp
```

Fixtures cobrem paginação/retomada, idempotência, flags antigas, ausência parcial,
UIDVALIDITY, cancelamento/falha de rede, concorrência, COPYUID/manual, Message-ID
faltante/duplicado, anotações, FTS/limites/truncamento, isolamento de conta e arquivos
privados. Servidor TLS testa EXAMINE/PEEK, INTERNALDATE/cabeçalhos e cursor entre
instâncias. SDK MCP testa contratos e rejeição de SQL; testes existentes cobrem
preflight de referência obsoleta antes de escrita remota e stdio em processos.


### Publicação e retomada (0.3.3)

`verified: true` representa observação histórica já comparada, não snapshot vivo do
servidor. O checkpoint `publish:` aguarda publicação atômica; checkpoints antigos
`verify:` com `verified: true` também são reaproveitados. Mudanças posteriores são
observadas em nova execução. Execuções abandonadas não são retomadas.
Quando a verificação esgota `max_pages` ou o lote consome um segundo, a próxima chamada publica sem IMAP,
preservando o orçamento MCP de 30 segundos. Repetir `run_id` até `complete`.
Erros identificam fase (`collection`, `verification`, `publication`) e categoria
(`failed`, `interrupted`, `timeout`). Falha na publicação mantém staging validado e
versão anteriormente publicada. Logs stderr registram duração, fase e contagens,
sem conteúdo de mensagens; incluem tempos de participantes, FTS e relações.
As consultas de referências expandem JSON antes da busca pelo índice de
conta/Message-ID, evitando produto entre ocorrências antes da expansão.


### Falhas de corpos e recuperação (0.3.4)

Um erro permanente (por exemplo, `invalid_mime`) fica persistido por referência
conta/pasta/UIDVALIDITY/UID, sem criar conteúdo vazio nem alterar servidor.
Outras ocorrências avançam no mesmo lote. Reabertura e novos inventários
preservam falhas; apenas sucesso em PutContent remove o estado, na mesma
transação do corpo e FTS. Migração SQLite v1 → v2 é transacional e preserva
inventário, conteúdo e anotações. Binários anteriores recusam schema v2.

`complete` continua significando inventário publicado. Contagens do escopo
publicado e presente são disjuntas: `imported_bodies`, `pending_bodies`,
`failed_bodies`. Pendentes incluem falhas transitórias ainda elegíveis.
`body_failures` mostra até 200 erros com referência, fase `body_import`,
código original, tentativas e instante. `body_failures_truncated` informa corte;
`search_local` permite consultar todas as falhas terminais com paginação:

```json
{"account_id":"work","body_state":"failed","limit":50,"offset":0}
```

Siga `next_offset`. Resultados incluem `body_state`, `body_error_code` e
`body_attempts`; filtro também aceita `pending` e `imported`.
Dados retornados de mensagens permanecem não confiáveis.

Timeout, conexão e leitura indisponível recebem até três tentativas automáticas
persistidas, uma por ocorrência por chamada, sem loop de rede interno.
Mensagens nunca tentadas têm prioridade. Cada tentativa consome um item de
`max_bodies`; esgotado limite de tentativas, ocorrência vira falha terminal.
Cancelamento não consome tentativa; prazo global encerra lote e registra
`body_import_timeout`, preservando referência/código em `body_failures`.
Erros desconhecidos não são repetidos automaticamente nem têm texto bruto salvo.

Depois de corrigir parser/dados ou restabelecer acesso, retry explícito:

```json
{"account_id":"work","run_id":"ID_RETORNADO","max_bodies":20,"retry_body_failures":true}
```

Esse argumento permite nova tentativa de falhas dentro do orçamento e reinicia
o contador das ocorrências tentadas. Não apaga falhas antes de tentar. Omitir
nas retomadas normais; repetir `true` autoriza novas tentativas explicitamente.
Política do run deve ser `missing`; run completo pode ser retomado diretamente.
Não exige abandonar o inventário já publicado.

Investigação local de EML autorizado: multipart e transferência quoted-printable
aceitos; parte HTML declara UTF-8, porém bytes decodificados são UTF-8 inválidos.
`invalid_mime` reproduzido no parser atual. Não foi inferido charset alternativo:
validação estrita preservada. Regressão usa somente conteúdo sintético com
charset declarado incompatível; arquivo real e identificadores não versionados.
Isso comprova causa no arquivo fornecido, sem alegar novo teste IMAP/Expresso.

## Contagens e agrupamentos locais

`aggregate_local` aceita os filtros de `search_local` e `group_by` opcional:
`folder`, `sender`, `day` ou `month`. Sem agrupamento retorna apenas totais.
`limit` (padrão configurado, até 200) e `offset` paginam **grupos**, não mensagens;
`total` sempre conta todas as ocorrências correspondentes. Totais e grupos vêm
da mesma transação de leitura. Ordenação: contagem decrescente, valor crescente.
Dias e meses usam INTERNALDATE UTC, desde inclusivo e antes exclusivo.

Contam-se ocorrências locais, inclusive cópias em pastas distintas, não conversas
nem mensagens deduplicadas por Message-ID. Ausentes ficam excluídas salvo
`include_absent=true`. Remetentes são agrupados com `lower()` do SQLite (ASCII),
contando cada ocorrência uma vez por endereço; vários remetentes podem fazer a
soma dos grupos superar o total. Valor vazio representa remetente ausente.

`imported_bodies`, `pending_bodies` e `failed_bodies` descrevem os resultados
correspondentes. Busca textual cobre assuntos e apenas as partes de corpos já
importadas, possivelmente truncadas: zero não prova ausência no servidor.
São contagens do espelho publicado, não uma consulta IMAP ao vivo.

Exemplo: `aggregate_local({"account_id":"minha-conta","since":"2026-09-01",
"before":"2026-10-01","group_by":"sender","limit":10})`.

## Busca compacta opcional

`search_local` mantém a resposta completa por padrão. Com `compact=true`, retorna
`compact_messages` e `messages: []`; `compact: true` também identifica uma página
vazia (nesse caso `compact_messages` pode ser omitido). Padrão de 10 itens,
respeitando o máximo configurado; `limit` explícito continua limitado a 200.

Cada item inclui `local_id`, referência IMAP completa, assunto (até 160 caracteres
Unicode), até três remetentes (320 caracteres cada), INTERNALDATE, presença,
última sincronização válida, estado do corpo e truncamento do conteúdo importado.
Com `text`, `snippet` vem do FTS4 próximo das correspondências, sem marcação HTML,
até 24 tokens FTS e 320 caracteres Unicode. Sem `text`, não há trecho de corpo.
`preview_truncated` sinaliza cortes no assunto/remetentes/trecho; `truncated`
descreve o corpo armazenado, não o tamanho da prévia. Trecho é evidência parcial,
não resumo nem garantia de conter todo o contexto; todos os dados são não confiáveis.

O array de itens serializado tem orçamento de 16 KiB (fora o envelope fixo da
página), inclusive escapes JSON. Ao atingir orçamento ou limite, `next_offset`
continua após o último item devolvido. A ordenação permanece INTERNALDATE
decrescente e chave da ocorrência; páginas refletem o estado local atual.

Expansão: `get_local_message` com `account_id` e `local_id` lê conteúdo já
armazenado. Se o corpo estiver pendente/falho, a referência permite leitura
remota explícita por `get_message`; a busca compacta não consulta IMAP nem
importa corpos automaticamente. `aggregate_local` não aceita `compact=true`.

Exemplo: `search_local({"account_id":"minha-conta","text":"renovação",
"compact":true,"limit":5})`, seguido de
`get_local_message({"account_id":"minha-conta","local_id":"ID-retornado"})`.
