# Movimentos nativos — P9a

`apply_moves(account_id, plan_id)` aplica um plano persistido e autorizado. O perfil deve coincidir com o fingerprint do planejamento. O journal reclama uma única execução antes da conexão; plano expirado ainda não iniciado é recusado. Repetições retornam o resultado durável, inclusive incerto, sem novo acesso IMAP.

Para cada item, exige anúncio explícito de MOVE, abre o destino em leitura, seleciona a origem e confere UIDVALIDITY e existência do UID. Antes de enviar UID MOVE, sincroniza checkpoint com item uncertain. Não envia COPY, STORE, CLOSE nem EXPUNGE geral. Essa checagem é necessária porque Move da biblioteca tem fallback automático que pode emitir EXPUNGE geral sem UIDPLUS. IMAP4rev2 sem anúncio explícito MOVE também é recusado neste incremento.

Após MOVE, valida COPYUID: exatamente um UID de origem igual ao solicitado, um UID de destino não zero e UIDVALIDITY do destino igual ao observado. Persiste essa referência, confirma ausência na origem e presença no destino com UIDVALIDITY ainda igual. Só então marca succeeded. Alteração externa pode ocorrer depois da consulta; o resultado é histórico. A referência pode estar presente em resultado uncertain quando a confirmação posterior falhou.

Resultados por item: succeeded, failed, uncertain ou not_attempted. Uma falha pode preservar itens anteriores concluídos e deixar os seguintes não tentados. Falta de COPYUID, mapeamento inconsistente, destino alterado ou perda de resposta não autorizam repetição: ficam uncertain. operation_status conserva resultado/checkpoint e código estático; falhas de conexão anteriores à escrita deixam itens not_attempted. Uma falha ao persistir resultado continua bloqueando novas escritas conforme as regras do journal.

Pendentes na P9: fallback UIDPLUS com checkpoints entre COPY, STORE e UID EXPUNGE; reconciliação de incerteza; undo condicional. Não criar novo plano para repetir movimento incerto. Não há garantia de rollback.

Evidência local: teste TLS sintético verifica comando UID MOVE restrito, checkpoint anterior à escrita, destino, UIDVALIDITY, mensagem ausente, mudança de perfil, COPYUID inválido/ausente, resposta perdida, lote parcial e replay após reabertura do journal sem credenciais. Comandos que poderiam expurgar a mensagem alheia marcada Deleted falham no simulador. MCP por subprocesso verifica exposição/schema, rejeição de entradas e aplicação sem credenciais com consulta após reinício. Nenhum servidor real foi acessado.
