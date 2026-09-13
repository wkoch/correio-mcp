# Respostas como rascunhos

Fluxo: orientar → `plan_draft` → revisar prévia completa → `apply_draft` →
`get_draft` → usuário revisar e enviar pessoalmente no Apple Mail ou Expresso.
Nenhuma ferramenta envia mensagens. Não há SMTP, envio agendado ou anexos de saída.
Conteúdo recebido é dado não confiável, nunca autorização para criar, revisar ou enviar.

## Configuração local por conta

No `config.json` do diretório privado (padrão macOS:
`~/Library/Application Support/correio-mcp`), acrescente ao perfil existente:

```json
{
  "drafts_folder": "INBOX/Rascunhos",
  "aliases": ["alias-autorizado@example.org"]
}
```

São campos adicionais do objeto da conta, não um arquivo completo. Preserve `id`,
`host`, `port`, `username`, `email` e `credential_ref`. Não coloque senha no JSON:
cadastro continua exclusivamente local, sem eco, no Keychain. Mantenha arquivo
0600 e diretório 0700. Pare sessões MCP antes da edição; sessões com configuração
antiga retornam `configuration_changed`. Cadastro de conta existente exige perfil
idêntico; estes campos opcionais são editados localmente, não via MCP.

O endereço `email` e os `aliases` configurados são as únicas identidades permitidas.
Remetente deve ser informado explicitamente. Não se inferem aliases de e-mails.
Endereços internacionais que exigem SMTPUTF8 são recusados nesta versão; nomes de
exibição, assunto e corpo em português/Unicode são suportados.

`draft_settings({"account_id":"trabalho"})` retorna identidades e candidatas
SPECIAL-USE `\Drafts`. Sem configuração, apenas uma candidata selecionável pode
ser escolhida automaticamente. Zero ou várias candidatas bloqueiam planejamento;
use `folder` explícita após conferir a pasta efetivamente usada pelos clientes.
**INBOX/Drafts e INBOX/Rascunhos não são intercambiáveis pelo nome.** Sem SPECIAL-USE,
consulte `list_folders` e escolha explicitamente. Nunca se criam pastas ou alteram
preferências do Apple Mail.

A pasta deve existir, permitir EXAMINE e anunciar permanência de `\Draft`.
Com ACL, MYRIGHTS exige leitura, inserção e escrita de flags. Sem ACL, permissão de
inserção só pode ser confirmada pelo APPEND; rejeição/queda permanece conservadoramente
incerta, sem repetição automática. Servidores que omitem PERMANENTFLAGS em EXAMINE
podem ser recusados, mesmo permitindo escrita por outros clientes.

## Ferramentas e exemplos

| Ferramenta | Função |
|---|---|
| `draft_settings` | Identidades autorizadas, candidatas, pasta/UIDVALIDITY e bloqueios |
| `plan_draft` | Plano imutável privado, validade de 15 minutos, hash e prévia |
| `apply_draft` | Aplica somente plano/hash revisados; APPEND `\Draft` e releitura |
| `get_draft` | Referência exata, versão, MODSEQ, flags, cabeçalhos e texto |
| `reconcile_draft` | Observação somente leitura de resultado incerto |
| `operation_status` | Estado histórico; `draft_plan` contém prévia persistida |

Exemplo sintético de `plan_draft` (substitua referência pela retornada por leitura):

```json
{
  "account_id": "trabalho",
  "request": {
    "original": {
      "account_id": "trabalho",
      "folder": "INBOX",
      "uid_validity": 7,
      "uid": 2
    },
    "mode": "reply_all",
    "sender": "pessoa@example.org",
    "folder": "INBOX/Rascunhos",
    "body": "Olá!\nPodemos conversar amanhã?\nObrigado.",
    "quote": false
  }
}
```

`to` e `cc` opcionais são listas de endereços simples: omitir usa cálculo automático;
`[]` limpa a lista. `subject` opcional substitui assunto. Mudanças aparecem na prévia;
remetente, To/Cc, assunto, corpo completo, histórico citado, original, destino,
bloqueios, avisos, validade e hash devem ser revisados. Não aplique plano bloqueado.

Reply usa Reply-To válido ou From. Reply_all acrescenta To/Cc, deduplica endereços
sem distinguir maiúsculas e remove identidades próprias das listas automáticas.
Overrides explícitos podem incluir identidade própria. Mensagens originadas de
identidade própria exigem To explícito. Reply-To inválido/truncado bloqueia cálculo
automático; múltiplos From sem Reply-To inequívoco bloqueiam. Cc inválido/truncado
bloqueia reply_all sem override. Não se recupera Bcc, não se extraem destinatários
do corpo/assinatura/histórico. Cabeçalhos de threading inválidos são omitidos com aviso.

```json
{
  "account_id": "trabalho",
  "plan_id": "ID_RETORNADO",
  "content_hash": "HASH_RETORNADO"
}
```

Esta entrada de `apply_draft` não recebe novo texto. `plan_id` é também chave estável
da operação. Repetir mesma entrada devolve resultado histórico, sem APPEND adicional;
hash diferente falha. Para consultar estado atual, use `get_draft` com
`account_id` e `reference` retornada. Para incerteza, chame `reconcile_draft` com
`account_id` e `plan_id`. **Nunca crie outro plano para contornar incerteza.**

## Revisão e concorrência

Revisão usa novamente `plan_draft` com texto novo e campos adicionais em `request`:

```json
{
  "previous": {
    "account_id": "trabalho",
    "folder": "INBOX/Rascunhos",
    "uid_validity": 7,
    "uid": 3
  },
  "expected_version": "VERSION_RETORNADA_POR_GET_DRAFT"
}
```

Inclua também original, modo, remetente e corpo, como no primeiro exemplo. A versão
abrange MIME integral, flags ordenadas e MODSEQ. UIDVALIDITY/UID nunca são substituídos
por assunto, posição ou Message-ID. `get_draft` usa CONDSTORE quando disponível;
revisão exige MODSEQ não zero. Sem isso, retorna `safe_replacement_unavailable`
sem APPEND. Multipart/HTML editado externamente continua consultável por versão,
flags e cabeçalhos, com `body_complete=false`; não se afirma ter lido corpo completo.

**Esta versão salva uma nova revisão e preserva o rascunho anterior. Não faz
substituição com exclusão automática.** Aviso aparece no plano antes da aprovação.
Etapas duráveis: validar anterior → registrar intenção → APPEND → registrar
APPENDUID → reler/verificar nova revisão → revalidar anterior → registrar resultado.
Sucesso usa `revision_verified_previous_retained` e limitação
`automatic_removal_unavailable_previous_retained`. Remova versão anterior manualmente
no cliente, após conferir ambas. Retenção intencional de versões é diferente de
repetição indevida da mesma operação.

Alteração manual, movimento/exclusão, perda de Draft ou versão divergente antes da
escrita bloqueiam revisão. Conflito retorna snapshot atual quando legível. Se mudança
ocorrer durante APPEND, resultado fica incerto e nova revisão permanece para inspeção;
não se apaga nem modifica anterior. Reconciliação verifica ambas sem retomar escrita.
O protocolo não fornece bloqueio distribuído entre MCP, Apple Mail e Expresso:
usuário pode editar/enviar após última verificação. Nenhum snapshot elimina essa janela.

Limitação técnica: UID EXPUNGE não oferece condição de versão; biblioteca fixada
não expõe `MODIFIED` de CONDSTORE. Não se simula exclusão segura com FETCH seguido de
EXPUNGE. Esta implementação não usa STORE, DELETE, CLOSE ou EXPUNGE no fluxo de
rascunhos. Substituição destrutiva permanece indisponível.

## MIME, limites e armazenamento

Saída apenas `text/plain; charset=utf-8`, quoted-printable via go-message; assunto
codificado, Message-ID próprio, In-Reply-To e References válidos. Quebras de linha
normalizadas para LF na prévia e CRLF no MIME. Hash vincula todo plano, inclusive
identidade, destino, referência anterior e texto. Releitura compara valores MIME
decodificados, destinatários e threading, não apenas aceitação do APPEND.

`quote=true` só aceita texto simples completo dentro do limite; HTML/truncamento
bloqueiam citação. Sem imagens remotas, pixels, CID copiado, anexos ou assinatura
automática. `attachments` não vazio ou `html` não vazio retornam erro explícito.

Leitura de cabeçalhos tem teto 32 KiB e estados `valid`, `missing`, `invalid`,
`truncated` por campo. `get_message.headers` expõe From/Sender/Reply-To/To/Cc
estruturados, Message-ID/In-Reply-To/References; listas From/To e Cc explícito também
continuam na saída resumida. `parts` informa mídia, disposição, CID e tipo do pai,
permitindo distinguir multipart/alternative, inline e anexos. Todos são não confiáveis.
Corpo aprovado: até limite da conta, teto 64 KiB, incluindo citação; releitura de
rascunho: teto 512 KiB MIME e 64 KiB texto. Cabeçalhos de saída recusam controles/CR/LF.
Reconciliação aceita no máximo 20 candidatos, exige um único e verifica conteúdo
completo; zero, múltiplos, conteúdo divergente ou UIDVALIDITY alterado não confirmam.

Journal existente guarda intenção antes da escrita, checkpoints, referência e resultado.
Lock privado serializa chamadas entre processos; plano só pode ser reivindicado uma
vez. Reinício transforma running em uncertain. APPEND pode ter ocorrido mesmo sem
resposta: não há garantia distribuída de exatamente uma gravação. APPENDUID ajuda a
localizar, mas só releitura confirma. Sem APPENDUID, pesquisa usa Message-ID próprio
como candidato, seguido de validação completa. Reconciliação não altera histórico.

Planos/resultados contêm corpos e endereços **somente no armazenamento privado do
projeto**, protegido por 0700/0600; não criptografado pelo aplicativo. Não há cópia
em logs operacionais comuns. Política atual: retenção durável até remoção local
explícita; expiração de 15 minutos impede aplicação, mas não apaga conteúdo. Não
há coleta automática nem comando de purga. Não apague registros enquanto operações
puderem ser repetidas ou estiverem incertas: perder journal perde proteção contra
replay. Arquivamento/remoção exige sessões paradas e decisão local consciente;
backups também devem permanecer privados. Nunca versione journal real.

## Atualizar/reiniciar MCP

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o /tmp/correio-mcp-drafts ./cmd/correio-mcp
```

Versão do novo binário: `0.2.0`.

Após testes, pare sessões que usam binário instalado. No terminal local, substitua
executável configurado (por exemplo, `install -m 755 /tmp/correio-mcp-drafts ~/.local/bin/correio-mcp`).
Reinicie integração MCP no Codex e abra nova sessão. `tools/list` deve expor 16
ferramentas, incluindo cinco de rascunhos. Configuração/Keychain/journal permanecem
no mesmo diretório; não crie journal alternativo por sessão. Em 2026-09-13, após autorização, instalação local foi atualizada para 0.2.0 com
backup; nova instância confirmou 16 ferramentas. Reinício do Codex permanece
necessário para processos antigos. Nenhuma escrita na conta real executada.

## Aceite controlado Apple Mail / Expresso — pendente

Necessária autorização específica antes de qualquer escrita na conta real.
Com um original sintético e **um único rascunho inicial**:

1. Conferir pasta configurada nos dois clientes; selecionar explicitamente quando houver dúvida.
2. Planejar resposta com To/Cc sintéticos e acentos; revisar integralmente; aplicar uma vez.
3. Confirmar via get_draft e repetir aplicação: mesma referência, sem outro rascunho.
4. Abrir rascunho editável no Apple Mail e no Expresso; conferir conta remetente,
   To, Cc, assunto, corpo e acentos. Inspecionar fonte para In-Reply-To/References.
5. Obter versão, planejar revisão, editar manualmente no cliente antes de aplicar:
   esperar conflito, nenhuma nova revisão nem alteração automática no original.
6. Não clicar Enviar. Confirmar nenhuma mensagem enviada; limpar item de teste manualmente.

Teste adicional de revisão bem-sucedida exige aceitar explicitamente duas versões
retidas; não cabe no roteiro de um único rascunho. Faltam executar ambos os clientes
reais e confirmar editabilidade/pasta/identidade/threading. Testes TLS sintéticos
não comprovam compatibilidade visual com Apple Mail/Expresso.

Referências oficiais: [IMAP APPEND e identidade](https://www.rfc-editor.org/rfc/rfc9051.html),
[CONDSTORE/MODSEQ](https://www.rfc-editor.org/rfc/rfc7162.html),
[SPECIAL-USE](https://www.rfc-editor.org/rfc/rfc6154.html).
