# Qualidade local — P11

Validado em 2026-09-12: macOS arm64, Go 1.25.13, cgo habilitado,
govulncheck v1.1.4. Os testes usam dados sintéticos, localhost e PTY;
o sandbox que impede essas operações não serve para executar a suíte completa.
Nenhum acesso real a Keychain ou Expresso nesta etapa.

## Reprodução

```sh
go version
go test ./...
go test -race ./...
go vet ./...
go test ./internal/imap -run '^$' -fuzz '^FuzzDecodeText$' -fuzztime=15s -parallel=2
go test ./internal/imap -run '^$' -fuzz '^FuzzDecodeCursor$' -fuzztime=15s -parallel=2
go test ./internal/mail -run '^$' -fuzz '^FuzzReference$' -fuzztime=15s -parallel=2
go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 -show verbose ./...
go build -o /tmp/correio-mcp-p11 ./cmd/correio-mcp
/tmp/correio-mcp-p11 version
```

Nesta execução, GOCACHE apontou para `/tmp/correio-go-cache`. Toolchain e scan
exigem acesso à rede quando não estão disponíveis em cache. Não definir o
opt-in do teste real Keychain durante estes comandos.

## Evidência e limites

RED real: scan com Go 1.25.4 terminou com 21 vulnerabilidades alcançáveis
na biblioteca padrão. Correção mínima: elevar versão Go em go.mod para 1.25.13.
GREEN: scan sem achados em símbolos ou pacotes importados; testes, race e vet
aprovados. Binário Mach-O arm64 compilado e comando version retornou 0.1.0.
Aviso anterior LC_DYSYMTAB não apareceu nesta execução.

Três alvos novos verificam limites/UTF-8 e round trip base64, assinatura e
isolamento de cursores, identidade JSON e rejeição de UIDs zero. Fuzz passou
por 15 segundos por alvo: 49.058, 87.487 e 1.058.805 execuções, respectivamente.
Esses testes ampliam cobertura do código existente; não houve falha funcional
de fuzz nem alteração de produção para corrigi-la. Fuzz limitado não prova
ausência de falhas e não cobre todo parser de protocolo/MIME.

Scan ainda lista dois avisos apenas no nível de módulo, sem pacote importado
afetado detectado neste build:

- [GO-2026-5970](https://pkg.go.dev/vuln/GO-2026-5970): x/text v0.14.0;
  versão corrigida v0.39.0.
- [GO-2026-5024](https://pkg.go.dev/vuln/GO-2026-5024): x/sys v0.41.0;
  versão corrigida v0.44.0, plataforma Windows.

Dependências mantidas neste incremento; reavaliar avisos ao mudar imports ou
plataforma. Scan é evidência datada, não garantia permanente. CI remoto,
assinatura/distribuição e aceite real Keychain/Expresso não foram executados.
