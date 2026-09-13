# Correio MCP

Servidor MCP local em Go para organizar e-mails IMAP pelo chat, com senha no Chaves do macOS. Primeiro perfil: Expresso CELEPAR.

**Estado:** versão 0.2.0, 16 ferramentas MCP: leitura IMAP/MIME, organização com journal durável e rascunhos de resposta verificados. Revisões preservam versão anterior; envio exclusivamente manual. Testes sintéticos aprovados. Aceite de rascunhos no Apple Mail/Expresso permanece pendente.

- [Instalação, cadastro e integração MCP](docs/setup.md)
- [Movimentos, undo e recuperação](docs/moves.md)
- [Plano detalhado](PLAN.md)
- [Andamento e pendências](docs/history.html)
- [Contratos MCP e evidência de testes](docs/mcp.md)
- [Escritas, resultados parciais e limites atuais](docs/writes.md)
- [Journal durável e planos](docs/journal.md)

Repositório Git local independente. Remoto: https://github.com/wkoch/correio-mcp

Envio inicial pendente: autenticação Git indisponível no terminal.

## Desenvolvimento

Requer Go 1.25.13 ou superior. Validação local:

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

As dependências IMAP estão fixadas em `go.mod`/`go.sum`; a versão IMAP adotada é uma beta, conforme a [decisão e testes da P3](docs/imap.md). O adapter Keychain exige macOS, cgo e as ferramentas de desenvolvimento da Apple. Executável em `cmd/correio-mcp`; consulte [instalação](docs/setup.md). Veja [credenciais e teste local optativo](docs/credentials.md).

[Configuração sintética de exemplo](examples/config.json): o login é preservado explicitamente; `credential_ref` deve ser igual ao `id` da conta. Nunca inclua senha no JSON. Campos desconhecidos são rejeitados e o documento tem limite de 1 MiB. Limites omitidos recebem os padrões: página 50, máximo 200, corpo 64 KiB e lote 200; valores explícitos devem ser positivos e não exceder esses tetos. O tamanho padrão da página pode ser ajustado até o máximo configurado.

As referências usam conta, pasta, UIDVALIDITY e UID; Message-ID não substitui essa identidade. TLS é obrigatório no adapter de conexão, sem opção de ignorar certificados. Nenhuma conexão real com Expresso foi validada.

Respostas em rascunho: [configuração, ferramentas e aceite](docs/drafts.md).
Revisões salvam nova versão, preservando anterior; envio permanece manual.

Espelho persistente SQLite/FTS, sincronização e anotações locais: [guia e contratos MCP](docs/mirror.md).
