# Movimentos seguros — P9a/P9b

`apply_moves(account_id, plan_id)` aplica um plano persistido e autorizado. O perfil deve coincidir com o fingerprint do planejamento. O journal reclama uma única execução antes da conexão; plano expirado ainda não iniciado é recusado. Repetições retornam o resultado durável, inclusive incerto, sem novo acesso IMAP.

Para cada item, exige anúncio explícito de MOVE ou UIDPLUS, abre o destino em leitura, seleciona a origem e confere UIDVALIDITY e existência do UID. Antes de enviar UID MOVE, sincroniza checkpoint com item uncertain. O fallback UIDPLUS envia COPY, STORE e UID EXPUNGE separadamente, conforme abaixo. Não usa CLOSE nem EXPUNGE geral. A biblioteca oferece fallback automático sem checkpoints; o caminho UIDPLUS usa diretamente as APIs Copy, Store e UIDExpunge. IMAP4rev2 sem anúncio explícito MOVE/UIDPLUS também é recusado neste incremento.

Após MOVE, valida COPYUID: exatamente um UID de origem igual ao solicitado, um UID de destino não zero e UIDVALIDITY do destino igual ao observado. Persiste essa referência, confirma ausência na origem e presença no destino com UIDVALIDITY ainda igual. Só então marca succeeded. Alteração externa pode ocorrer depois da consulta; o resultado é histórico. A referência pode estar presente em resultado uncertain quando a confirmação posterior falhou.

Resultados por item: succeeded, failed, uncertain ou not_attempted. Uma falha pode preservar itens anteriores concluídos e deixar os seguintes não tentados. Falta de COPYUID, mapeamento inconsistente, destino alterado ou perda de resposta não autorizam repetição: ficam uncertain. operation_status conserva resultado/checkpoint e código estático; falhas de conexão anteriores à escrita deixam itens not_attempted. Uma falha ao persistir resultado continua bloqueando novas escritas conforme as regras do journal.

Pendentes na P9: reconciliação de incerteza e undo condicional. Não criar novo plano para repetir movimento incerto. Não há garantia de rollback.

Evidência local: teste TLS sintético verifica comando UID MOVE restrito, checkpoint anterior à escrita, destino, UIDVALIDITY, mensagem ausente, mudança de perfil, COPYUID inválido/ausente, resposta perdida, lote parcial e replay após reabertura do journal sem credenciais. Comandos que poderiam expurgar a mensagem alheia marcada Deleted falham no simulador. MCP por subprocesso verifica exposição/schema, rejeição de entradas e aplicação sem credenciais com consulta após reinício. Nenhum servidor real foi acessado.

## Fallback UIDPLUS — P9b

Na ausência de MOVE explícito, UIDPLUS permite a sequência abaixo. A origem precisa permitir a flag Deleted antes de copiar.

1. Persistir checkpoint uncertain/copy_not_verified e enviar UID COPY de um único UID.
2. Validar COPYUID com origem exata, destino único não zero e UIDVALIDITY do destino esperado. Persistir a referência como copy_mapped. Sem mapeamento válido, interromper o item sem STORE/EXPUNGE.
3. Abrir o destino em leitura e confirmar UIDVALIDITY e presença da cópia. Selecionar novamente a origem, conferir UIDVALIDITY, existência, permissão de Deleted e UIDPLUS ainda anunciado.
4. Persistir delete_not_verified, adicionar somente Deleted com UID STORE +FLAGS.SILENT e verificar a flag. Se a origem já estava Deleted, preservar esse estado e dispensar STORE.
5. Conferir UIDPLUS novamente, persistir expunge_not_verified e enviar exclusivamente UID EXPUNGE do UID de origem. Confirmar ausência na origem e presença no destino antes de marcar succeeded.

Nenhuma escrita é enviada antes de concluir a anterior. Perda de resposta em qualquer fase mantém o item uncertain; apply_moves não retoma nem repete operações. Mudanças externas entre consultas continuam possíveis: não há transação distribuída entre pastas. Falhas após COPY podem deixar duas cópias, ou a origem marcada Deleted; a referência de destino e o último checkpoint ficam disponíveis para a futura reconciliação. Não mudar IDs para forçar nova tentativa.

Testes TLS cobrem sucesso, COPYUID inválido/ausente, cópia ausente, mudanças de UIDVALIDITY, flag não permitida, origem previamente Deleted, retirada de UIDPLUS antes/depois de STORE, STORE ignorado, EXPUNGE ignorado e perda de resposta em cada escrita. O servidor sintético confere checkpoints antes de aceitar cada comando e preserva uma mensagem alheia Deleted. Reabertura do journal prova replay sem credenciais e sem repetir COPY/STORE/EXPUNGE.
