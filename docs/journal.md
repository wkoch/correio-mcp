# Journal durável e planos — P8

`internal/journal.Open` abre um diretório privado; seu pai deve existir. `imap.Options.Journal` recebe a instância aberta, compartilhada pelos handlers. CREATE, STORE e planejamento recusam operação sem journal. Leituras IMAP continuam possíveis sem journal. A aplicação fecha o store depois de encerrar os handlers; `Close` recusa fechamento enquanto há execução ativa. O caminho e a composição da CLI permanecem na P10.

## Persistência e recuperação

Diretório 0700 e arquivos regulares 0600 pertencentes ao usuário atual. Arquivos de lock/registros recusam symlinks e hardlinks; o diretório final não pode ser symlink. Um lock exclusivo não bloqueante mantém um único proprietário por diretório. Desde 0.1.1 a CLI mantém essa propriedade durante uma operação completa, e não durante toda a sessão stdio. A espera cancelável acontece antes de abrir o Store; cada aquisição recarrega todos os registros. Recuperação só acontece sob exclusividade, portanto nunca converte a operação ativa de outro processo em uncertain. O formato do journal não mudou. Implementação atual usa APIs Unix, destinada ao macOS do projeto. Não há credencial, corpo ou sessão MCP no journal: somente intenção de operação, referências, destinos, flags/resultados e hash do perfil/argumentos. Esses metadados também são privados e não devem ir para Git.

Cada registro JSON tem versão, conta, ID, tipo, fingerprint, intenção, estado, horários, expiração e resultado/código estático. O nome do arquivo é o SHA-256 da chave conta/ID. Gravação usa temporário no mesmo diretório, sync do arquivo, rename atômico e sync do diretório. O diretório pai é sincronizado ao abrir. Limites: 1 MiB por registro, 10.000 registros e 64 MiB de JSON carregado; não há descarte automático. Arquivos temporários `.pending-*` de uma interrupção são ignorados e podem permanecer privados em disco. O limite de 64 MiB não inclui esses temporários órfãos nem overhead de memória.

Registros inválidos, permissões impróprias e falhas de persistência interrompem escritas com erro estático. Não se recria automaticamente um journal corrompido. Falha ao salvar conclusão impede anunciar sucesso, deixa a intenção durável e bloqueia novas operações na instância. Não remover arquivos para contornar erro ou capacidade: operação incerta exige reconciliação. Sync/rename seguem garantias do sistema de arquivos local; não foi simulado defeito de hardware ou perda elétrica, nem validado volume de rede.

`Execute` sincroniza `running` antes de chamar o executor. Repetições concorrentes com a mesma conta/ID/argumentos esperam a primeira chamada; repetições posteriores retornam o resultado armazenado, inclusive após reabertura. Reutilizar ID com argumentos, tipo ou perfil diferente é conflito. Não há fallback em memória.

CREATE registra sua intenção antes da conexão. STORE registra referências e mudanças antes da conexão e checkpoints do lote, inclusive marcando o item como incerto **antes** de enviar STORE. Assim, itens concluídos, item em andamento e itens não tentados podem ser preservados. Resultados finais parciais são mantidos. Mensagens de erros do provedor não são persistidas.

Ao abrir, todo `running` vira `uncertain`, com código `interrupted`, mantendo último checkpoint. Ele nunca é executado novamente automaticamente. Uma operação pode ter sido interrompida antes de qualquer efeito e ainda assim ser classificada conservadoramente como incerta. Ausência de resultado verificável retorna `operation_uncertain`; `operation_status` mostra a intenção/estado histórico relevante. P9 já executa UID MOVE nativo e fallback UIDPLUS; reconciliação somente leitura está disponível; undo permanece pendente. Nunca repetir uma cópia para resolver incerteza.

## Planos

`plan_moves(account_id, items)` recebe até 200 itens (ou teto de lote configurado menor). Cada item tem `reference` completa e `destination`. Rejeita duplicatas, referências de outra conta, destino igual à origem e nomes inválidos. Cria ID aleatório e plano imutável com validade de 15 minutos, itens e aviso de validação pendente. Planejamento persiste dados locais; não acessa Keychain, não conecta ao IMAP e não move mensagens.

A identidade do perfil e os itens entram no fingerprint, conferido por ApplyMoves antes de reclamar o plano. UIDVALIDITY, existência, pasta de destino e anúncio explícito de MOVE/UIDPLUS são conferidos antes da escrita. O primitivo `Store.Apply` reclama apenas um plano `planned` ainda válido e grava `running` antes do callback; repetições retornam o registro existente. Planos incertos/terminais não são executados novamente. A ferramenta `apply_moves` foi adicionada na P9a; veja docs/moves.md.

`operation_status` aceita conta e exatamente um de `operation_id` ou `plan_id`. Retorna tipo, estado, horários, expiração, resultado/checkpoint e plano quando aplicável. São dados históricos, não nova consulta ao servidor de e-mail. Consulta de outra conta não revela o registro. Tipos conhecidos de estado: planned, running, succeeded, failed, uncertain; leitura também reconhece undone para evolução na P9.

## Evidência

TDD: RED com store/tipos ausentes, journal obrigatório ausente, planejamento ausente e MCP sem as duas novas ferramentas. GREEN cobre permissões, symlink, corrupção, lock exclusivo, oito chamadas concorrentes com uma execução, conflito de ID, isolamento de conta, cópias imutáveis de resultados, falha simulada ao persistir conclusão, checkpoints parciais, expiração e execução única de plano.

Um subprocesso termina deliberadamente dentro do callback após gravar intenção: reabertura recupera uncertain e não chama o executor novamente. CREATE verificado e CREATE com resposta perdida não são repetidos nem acessam credenciais após reabrir o journal. Cliente oficial MCP cria plano, fecha o subprocesso, abre outro e consulta o mesmo plano durável. Na P8 o servidor completo anunciava oito ferramentas; P9a adiciona apply_moves, totalizando nove. O teste de aplicação sem credenciais também verifica resultado não tentado e status após reinício. Backends de teste somente leitura/escrita continuam com quatro/seis conforme suas interfaces.

`go test -race ./...`, `go vet ./...` e `go build ./...` passaram; testes finais do journal também passaram após os ajustes de limites. O aviso conhecido LC_DYSYMTAB do linker Apple permanece. Todos os arquivos operacionais usados são temporários e sintéticos. Nenhum Keychain ou Expresso real foi acessado; movimentos foram testados somente em servidor sintético.

P9b acrescenta checkpoints copy_not_verified, copy_mapped, delete_not_verified e expunge_not_verified ao fallback UIDPLUS. A referência retornada por COPYUID é persistida antes da remoção da origem; falhas e resultados incertos não são retomados pelo replay. Detalhes e evidência em [movimentos](moves.md).

P9c: reconcile_moves lê o plano/checkpoint e consulta referências via IMAP somente leitura. Não altera State, UpdatedAt ou Result do registro. Resultados históricos de apply_moves permanecem idempotentes mesmo quando a observação atual difere; consultas podem ser repetidas para obter novas observações, sem escrita IMAP.

P9d: undo_moves usa Execute com intenção própria (ID original, movimentos inversos e condições) e ID determinístico por plano. Fingerprint inclui perfil e intenção. O executor compartilhado grava checkpoints no registro da compensação. Histórico original não muda; succeeded/failed/uncertain descrevem o undo, enquanto undone permanece reservado. Reabertura e replay nunca retomam a reversão. Resultados recusados também são duráveis.
