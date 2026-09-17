# Correio MCP — plano de implementação

Data: 2026-09-12. Estado: P1–P11 implementadas e verificadas localmente; teste real Keychain aprovado com item sintético; conexão Expresso e diagnóstico MCP stdio aprovados; leitura e ciclo flags/MOVE/undo reais aprovados em pastas autorizadas; integração persistente Codex configurada; carregamento das ferramentas em nova sessão (P12) pendente.

## 1. Objetivo e entrega

Servidor MCP local em Go para consultar e organizar contas IMAP pelo chat. Primeiro perfil: Expresso CELEPAR. Senha exclusivamente no Chaves do macOS. A classificação por projeto pertence ao chat; o servidor valida entradas e executa operações determinísticas. Não depende de Poe/Ollama.

Nome técnico e executável: `correio-mcp`. Pasta atual: `/Users/wkoch/Documents/GitHub/correio-mcp`. Repositório Git independente; implementação atual na branch `codex/native-moves`. Publicação GitHub e local definitivo poderão ser escolhidos pelo usuário; não são necessários para começar. Não copiar credenciais, binários ou histórico Git dos projetos anteriores.

Entrega final: código, testes, binário macOS, configuração de exemplo sem segredos, instruções de instalação e integração MCP, este plano atualizado e `docs/history.html`. Não declarar integração Expresso validada sem teste real.

## 2. Escopo da primeira versão

Inclui perfis de conta configuráveis, TLS obrigatório, autenticação usuário/senha, leitura de qualquer pasta selecionável, pesquisas, cabeçalhos e corpos sob demanda, metadados de anexos, criação de pastas, alteração de flags permitidas e movimentação em lote auditada. Uma conta inicial, arquitetura preparada para múltiplos perfis sem misturar identificadores.

Fora da primeira versão: SMTP, exclusão permanente, remoção de pastas, agendamento, classificação autônoma dentro do servidor, OAuth, interface web e download arbitrário de anexos. Regras de projetos aprovadas poderão ficar em documento local privado, sem acoplar o motor IMAP a elas.

## 3. Arquitetura e dependências

- `cmd/correio-mcp`: comandos `serve`, `account add`, `account check`, `account remove`, `version`.
- `internal/config`: perfis sem senha, validação, limites e diretórios de dados.
- `internal/credentials`: interface SecretStore e implementação macOS Keychain.
- `internal/mail`: tipos, validação e serviços independentes de protocolo.
- `internal/imap`: conexão, capabilities, pesquisa, MIME e mutações.
- `internal/mcpserver`: SDK MCP, schemas, handlers, erros e stdio.
- `internal/journal`: planos, idempotência, resultados e recuperação.
- `testdata`: mensagens sintéticas; `docs`: operação e histórico humano.

P6 usa SDK oficial `modelcontextprotocol/go-sdk v1.7.0`, com schemas por `google/jsonschema-go v0.4.3`; veja `docs/mcp.md`. P3 avaliou a estável `emersion/go-imap v1.2.1` e adotou `emersion/go-imap/v2 v2.0.0-beta.8`, pois permite impedir logs brutos desde a construção do cliente. Exceção à preferência por versão estável registrada em `docs/imap.md`; APIs de conexão testadas localmente. `go-message v0.18.2` e go-sasl estão fixados como dependências transitivas em go.mod/go.sum, sem atualização automática; parsing MIME será validado em P5. O código antigo é referência de comportamento, não um pacote a copiar integralmente. Verificar Go mínimo exigido antes de fixar toolchain; Go inicial: 1.25.4; P11 exige 1.25.13 após scan detectar vulnerabilidades alcançáveis na biblioteca padrão. P1 usa somente a biblioteca padrão; dependências externas serão avaliadas e fixadas nas etapas que as utilizam.

Transporte inicial stdio: stdout exclusivamente MCP; logs redigidos em stderr. SDK trata negociação/lifecycle/JSON-RPC; testar por cliente real do SDK. Sem servidor HTTP exposto. Cada conexão IMAP tem uso serializado, timeout, cancelamento e fechamento definidos; limitar concorrência por conta.

## 4. Contratos de ferramentas

Todas recebem `account_id` quando aplicável. Validar schemas e regras de negócio; retornar dados estruturados, limites aplicados, truncamento e erros reconhecíveis. Anotações MCP descrevem leitura/escrita, mas não substituem validação.

| Ferramenta | Entrada principal | Resultado |
|---|---|---|
| account_status | conta | conexão, capabilities e recursos disponíveis, sem senha |
| list_folders | conta, cursor | nome, delimitador, atributos, selecionável |
| search_messages | pasta, período, remetente, destinatário, assunto, flags, cursor, limite | referências e cabeçalhos; sem corpos por padrão |
| get_message | referência, limite de corpo | cabeçalhos, corpo textual, anexos disponíveis, truncamento |
| create_folder | nome completo, operation_id | pasta criada ou já existente |
| set_flags | referências, flags a adicionar/remover, operation_id | resultado por mensagem |
| plan_moves | referências e destinos | plano persistente, resumo, avisos, validade |
| apply_moves | plan_id | resultados por item e referências de destino quando verificáveis |
| operation_status | operation_id ou plan_id | progresso, falhas, resultado incerto |
| reconcile_moves | plan_id | observação atual de origem/destino, sem retomar escritas |
| undo_moves | operation_id | reversão validada por item, ou motivo da impossibilidade |

Referência: conta + pasta + UIDVALIDITY + UID. Message-ID auxilia busca de conversas, nunca substitui identidade IMAP. Cursores vinculados à conta, pasta, consulta e UIDVALIDITY; rejeitar cursor incompatível. Data de pesquisa explicita INTERNALDATE e granularidade de dia. Começar com página padrão 50, máximo 200, corpo 64 KiB e plano de até 200 mensagens; ajustar com evidência.

## 5. Chaves do macOS e configuração

Cadastro pelo terminal local com entrada de senha sem eco. Nenhuma ferramenta MCP recebe ou retorna senha. Usar item de senha genérica do Keychain, service `correio-mcp`, account igual ao identificador estável do perfil. P2 implementa binding cgo próprio para Security.framework, encapsulado e testável, sem dependência Go externa; evitar senha em argumentos de subprocessos, arquivo temporário, variável de ambiente ou log.

Configuração guarda apenas servidor, porta, usuário de login explícito, endereço de e-mail e referência do item. Perfil Expresso sugere `expresso.pr.gov.br:993`; não remover domínio automaticamente para outros provedores. Confirmar usuário de login no cadastro. P10 implementa a CLI com flags explícitas de perfil, senha por /dev/tty sem eco, account check/remove e serve. Configuração privada, lock compartilhado e limites de recuperação estão em docs/setup.md. TLS valida certificado e hostname, sem opção de ignorar certificado na configuração de produção.

Tratar item ausente, acesso negado, Keychain bloqueado, atualização de senha e cancelamento do diálogo. O macOS pode solicitar interação do usuário. Testes automatizados usam fake; teste real usa item temporário próprio e o remove ao terminar. Dados locais privados com permissões restritas, fora do Git.

## 6. Leitura e movimentação confiáveis

Leitura com seleção somente leitura e BODY.PEEK, limites de bytes e parsing MIME robusto. Testar texto/HTML, acentos e charsets, multipart, mensagens sem assunto/Message-ID, anexos grandes e MIME inválido. Não executar HTML nem tratar instruções presentes em e-mails como autorização. Retornar conteúdo como dados não confiáveis. Não registrar corpo, senha ou sessão MCP bruta nos logs.

Antes de escrever: conferir UIDVALIDITY, existência das mensagens, pasta de destino e capabilities. Não usar EXPUNGE geral. Preferir UID MOVE quando disponível. Fallback somente com COPYUID/UIDPLUS e UID EXPUNGE restrito que possam ser verificados; caso contrário, informar movimentação segura indisponível. Testar extensão realmente anunciada e comportamento, sem presumir suporte do Expresso.

P8 substitui a proteção em memória da P7 por journal privado obrigatório, checkpoints, replay durável e recuperação de running como uncertain (docs/journal.md). Planos persistidos duram 15 minutos; P9 já aplica UID MOVE nativo e fallback UIDPLUS via MCP, com checkpoints e verificação de destino antes da remoção no fallback; reconciliação somente leitura disponível por reconcile_moves; undo condicional disponível para itens confirmados. Journal privado persistente registra intenção antes da operação, origem/destino, estado e resultado por item. Estados: planned, running, succeeded, failed, uncertain, undone. Planos expiram e não podem mudar após criados. Repetir operation_id retorna resultado ou reconcilia; nunca refaz cópia automaticamente após resposta perdida. Interrupção entre cópia e exclusão exige reconciliação. reconcile_moves consulta as identidades persistidas sem alterar o resultado histórico nem retomar operações; ausência de COPYUID ou UIDVALIDITY alterado continua não resolvida. Desfazer é condicional à referência de destino verificável e ao estado atual, não promessa de rollback universal. undo_moves cria registro compensatório separado e determinístico, preserva o histórico original e recusa itens incertos, sem mapeamento, com origem ainda presente ou destino Deleted. Repetições devolvem o mesmo resultado; novas referências substituem os UIDs anteriores. O estado undone permanece reservado; a compensação registra succeeded/failed/uncertain. Não usar apenas Message-ID para resolver duplicatas.

## 7. Etapas de TDD e commits

Para cada incremento: escrever teste de comportamento → executar e observar falha relevante → implementar mínimo → executar testes → refatorar → atualizar histórico → commit coeso com testes verdes. Registrar evidência curta de RED/GREEN, sem transcript completo. Não fazer commit que apenas aparenta testar espelhando a implementação.

| ID | Etapa / casos primeiro | Critério de conclusão | Commit sugerido |
|---|---|---|---|
| P0 | Pasta, Git, plano e histórico | documentos presentes e estado limpo | docs: establish implementation plan |
| P1 | Tipos/config: campos inválidos, perfis distintos, limites | contratos e módulo compilam; testes verdes | feat: define account and message contracts |
| P2 | SecretStore: ausência, negação, atualização e remoção | senha fora de argumentos/logs; teste Keychain separado | feat: integrate macOS Keychain |
| P3 | IMAP: TLS inválido, login falho, timeout, desconexão | adapter testado em servidor local com TLS | feat: connect and inspect IMAP accounts |
| P4 | Pastas/pesquisa: delimitadores, Unicode, paginação, UIDVALIDITY | leituras funcionam entre pastas sem alterar flags | feat: add bounded mailbox searches |
| P5 | MIME: corpus sintético, truncamento, anexos e falhas | leitura limitada e metadados consistentes | feat: read message content safely |
| P6 | MCP: initialize, tools/list, tools/call, entradas inválidas, cancelamento | teste ponta a ponta por subprocesso stdio | feat: expose read tools over MCP |
| P7 | Escrita: pastas existentes, flags permitidas e validação | criar pasta/flags com resultados verificáveis | feat: add folder and flag operations |
| P8 | Planos/journal: repetição, queda, resposta perdida, falha parcial | replay não duplica ações; estado incerto preservado | feat: add durable move plans |
| P9 | Move/undo: MOVE, UIDPLUS, sem extensões, mensagem externa Deleted | nenhuma mensagem fora do lote expurgada | feat: execute and reconcile scoped moves |
| P10 | CLI/documentação: cadastro, serve, configuração e erros | instalação reproduzível e diagnóstico útil | docs: document setup and recovery |
| P11 | Qualidade: race, vet, fuzz, vulnerabilidades e build | verificações aprovadas; limitações registradas | test: verify release workflows |
| P12 | Expresso real e integração no cliente MCP | leitura real e teste de mutação isolado verificados | docs: record Expresso acceptance results |

Cada etapa pode ter commits menores coerentes. Usar branch de trabalho quando iniciar implementação e integrar após verificações. Não fazer push ou publicar release como consequência de commit local. Confirmar destino/visibilidade de GitHub antes da publicação. Não alterar configurações globais Git.

## 8. Estratégia de validação

Unidade: serviços com fake determinístico; cenários negativos e invariantes de identidade. Integração: servidor IMAP local com dados sintéticos e TLS, incluindo scripts de falha de rede. Testar separadamente servidores com MOVE, somente UIDPLUS e nenhuma extensão. Teste deve detectar remoção indevida de mensagem alheia marcada Deleted.

MCP ponta a ponta: lançar binário e conectar cliente SDK; negociação, ferramentas, schemas, erro estruturado, shutdown e stdout limpo. Testar escritas pelo mesmo caminho MCP, não apenas chamando funções Go.

Comandos finais previstos: `go test ./...`, `go test -race ./...`, `go vet ./...`, build macOS e `govulncheck ./...` com versões registradas. Fuzz com duração limitada para parser MIME e validação de referências/cursores. Cobertura orienta lacunas; número isolado não comprova confiabilidade. CI sem segredos com testes sintéticos; job macOS para adapter/compilação quando GitHub estiver disponível.

Aceite real: usuário cadastra senha localmente; consultar capabilities/pastas e poucas mensagens conhecidas. Escrita apenas em pasta temporária e mensagens sintéticas combinadas com o usuário; verificar flags, move, referência de destino e undo. Não executar aplicativo antigo nem mover e-mails empresariais para validar o código. Se faltar interação/credencial, marcar P12 pendente, distinguindo código testado localmente de compatibilidade real comprovada.

## 9. Histórico e definição de pronto

`docs/history.html` é a fonte concisa do andamento: uma linha por etapa com estado, evidência e próxima pendência; eventos só para decisão importante, teste relevante ou bloqueio. Atualizar junto de cada commit significativo, sem corpos de e-mail, credenciais ou detalhes pessoais. Plano muda quando escopo/decisão mudar; Git guarda o histórico completo.

Pronto: P1–P12 concluídas, instalação documentada, testes sem falhas, limitações conhecidas registradas, senha no Keychain, journal e recuperação comprovados, Git limpo e commit final identificado. Publicação GitHub é separada e depende da escolha do destino.

## 10. Referências e decisões a confirmar

- SDK MCP oficial: https://github.com/modelcontextprotocol/go-sdk
- Biblioteca IMAP: https://github.com/emersion/go-imap
- Keychain Services: https://developer.apple.com/documentation/security/keychain-services
- Projetos locais de referência: automailDay e automailAll em `/Users/wkoch/Documents/Claude/Code`.

Remoto definido pelo usuário: `https://github.com/wkoch/correio-mcp.git`. Origin configurado; primeiro push pendente de autenticação Git (HTTPS sem credencial disponível; SSH recusado). Preservar a visibilidade já escolhida no GitHub.

Pendências do usuário: disponibilizar autenticação Git para envio; cadastro local de credencial e mensagens/pasta de teste para aceite real. Essas respostas não impedem a implementação e os testes sintéticos. Local atual e nome podem ser alterados antes da implementação.


## 11. Correção de sessões simultâneas (0.1.1)

Substituir propriedade vitalícia do journal por propriedade exclusiva durante cada operação completa na CLI. initialize/tools/list independem do journal; ferramentas serializam efeitos e recarregam estado sob flock. Não remover lock nem criar históricos por sessão. Configuração alterada invalida sessões antigas; cadastro/diagnóstico usam o mesmo lock. Mantidos Keychain, protocolos, formato, replay, checkpoints, reconciliação e undo. Custo aceito: serialização global por diretório e recarga integral a cada ferramenta; espera entra no prazo MCP de 30 s.

Regressão RED: sessão ociosa impede account check com ErrLocked. Integração sintética: dois processos MCP simultâneos, onze tools, account_status, IDs iguais/distintos, desconexão, reconexão, cancelamento e SIGKILL após intenção/efeito. Aceite manual na instalação atual em duas tarefas segue o roteiro de docs/setup.md; nenhum e-mail real usado nesta correção.

## 12. Rascunhos de resposta (D1–D3)

Leitura estruturada, identidades configuradas, SPECIAL-USE, planos privados imutáveis,
APPEND Draft, verificação MIME, idempotência e reconciliação somente leitura.
Revisões exigem referência/versão/MODSEQ e salvam nova versão mantendo anterior;
exclusão automática indisponível por falta de operação atômica condicionada à versão.
Sem SMTP, envio, HTML/anexos de saída ou testes de escrita na produção.
Contratos, configuração, retenção e aceite manual em docs/drafts.md.
D1: cabeçalhos/configuração; D2: planos/aplicação/revisão/MCP; D3: falhas/aceite/docs.

D1–D3 concluídas localmente em 2026-09-13, versão 0.2.0: testes/race/vet/build verdes;
fuzz de cabeçalhos e scan sem vulnerabilidades alcançáveis. Aceite visual real e
instalação/reinicialização pendentes, conforme docs/drafts.md.

## 13. Espelho SQLite local (M1–M3)

Escopo adicional autorizado em 2026-09-13: inventário persistente, corpos progressivos,
FTS, reconciliação e anotações locais, sem acessar contas reais nesta implementação.
`internal/mirror` separa observação IMAP, staging, identidade local, conteúdo e
anotações do journal operacional. SQLite/FTS4 via go-sqlite3 v1.14.32 (cgo,
compatível com toolchain macOS já necessário para Keychain); schema v1 transacional.

M1: armazenamento privado, publicação por pasta, identidade, FTS, retomada.
M2: adapter UID/EXAMINE/PEEK, verificação paginada, COPYUID do journal, seis tools MCP.
M3: falhas, concorrência, limites, documentação e verificações finais.

RED observado: API de armazenamento inexistente; corpo não avançava após inventário;
erro anterior impedia retomada; COPYUID perdido antes de inventariar destino;
ID local de destino não preservava anotações; perfil reconfigurado reutilizava conta.
GREEN: regressões corrigidas e suíte geral aprovada durante desenvolvimento.
Validação final, limites e comandos em docs/mirror.md. CONDSTORE/QRESYNC não usados
neste adapter; fallback completo verifica mensagens antigas sem reler corpos já
armazenados. Consistência por pasta, sem alegar snapshot atômico do servidor.

M1–M3 concluídas localmente, versão 0.3.0. Verificação persistida obrigatória para publicação;
recuperação de run_id após resposta perdida. Testes/race, vet, build e scan Go verdes;
scan não cobre C embutido do SQLite. Instalação e carga real posteriores, fora desta tarefa.

## 14. Falhas individuais de corpos (0.3.4)

SQLite v2 registra falhas por ocorrência; importação continua após erro permanente.
Retries transitórios limitados a três tentativas entre chamadas, retry explícito,
contagens disjuntas e consulta paginada por estado. Diagnóstico de corpos separado
de verificação/publicação. Conteúdo e falha são atualizados atomicamente com FTS.
EML fornecido analisado localmente: texto declarado UTF-8 contém bytes inválidos;
manter parser estrito. Testes usam dados sintéticos; nenhuma escrita IMAP autorizada
ou necessária para esta correção.

## 15. Consultas locais direcionadas

Escopo autorizado em 2026-09-17: contagens/agrupamentos SQL e modo compacto
opcional com trechos, expansão pelas ferramentas existentes. Preservar busca
cronológica completa e SQLite/FTS4. Contar ocorrências locais por conta, não
identidades inferidas; agrupamentos por pasta/remetente/dia/mês, com paginação
apenas dos grupos e disponibilidade dos corpos. Compartilhar filtros da busca.
Validar com TDD e dados sintéticos, sem acesso Expresso. Ganho de latência ou
tokens da tarefa completa depende de avaliação posterior; não prometer percentuais.

Implementadas na versão 0.4.0: `aggregate_local` e `search_local(compact=true)`.
Modo completo preservado; compacto padrão 10, array de itens até 16 KiB,
prévias Unicode limitadas e trechos FTS4, expansão por local_id/referência.
RED: APIs ausentes, ferramenta desconhecida e versão anterior no teste stdio.
GREEN: testes gerais/race/vet/build, contratos MCP e paginação sem perda sob
orçamento. Fixture com cabeçalhos extensos: JSON compacto 733 bytes, completo
2.441 bytes; não equivale a benchmark de tokens ou latência em e-mails reais.
