# Credenciais no macOS

`internal/credentials` fornece `SecretStore` (`Get`, `Set`, `Delete`) e `NewKeychain`. O adapter usa cgo e Security.framework diretamente: nenhum subprocesso recebe a senha. O item é uma senha genérica com service `correio-mcp` e account igual ao identificador validado do perfil. Atualização e remoção sempre restringem a consulta a essa classe, service e account. Remover um item ausente é idempotente.

O adapter utiliza o Keychain baseado em arquivos do macOS, adequado a uma ferramenta de terminal local sem assinatura de aplicativo. A decisão segue a [nota técnica TN3137 da Apple](https://developer.apple.com/documentation/technotes/tn3137-on-mac-keychains). A atualização utiliza [SecItemUpdate](https://developer.apple.com/documentation/security/secitemupdate(_:_:)) e cria o item apenas quando ausente; uma criação concorrente recebe uma nova tentativa limitada de atualização.

Requer macOS, cgo e as ferramentas de desenvolvimento da Apple. Sem esses requisitos, o construtor retorna `ErrUnsupported`; não há armazenamento alternativo em texto. O cadastro pelo terminal sem eco será implementado com a CLI. Nenhuma ferramenta MCP deve receber senha.

Erros distinguem item ausente, acesso negado, interação necessária/Keychain bloqueado, serviço indisponível e diálogo cancelado. Falhas desconhecidas retornam erro genérico sem incluir a entrada ou o segredo. O macOS pode apresentar um diálogo nas operações; chamadas nativas são síncronas e não oferecem cancelamento por contexto Go. A biblioteca não tenta desbloquear o Keychain automaticamente.

`Get` retorna bytes pertencentes ao chamador; usar `clear` após o consumo. `Set` não retém o buffer do chamador. A cópia nativa temporária de leitura é apagada antes de liberada. Isso reduz a permanência de dados, mas não garante a eliminação de todas as cópias feitas pelo runtime ou pelo framework.

## Testes

`go test ./...` usa backend simulado, sem acessar o Keychain. Cobre ausência, atualização, isolamento entre contas, remoção idempotente, validação prévia e tradução de falhas. O adapter nativo é compilado nesses testes no macOS, mas suas operações reais não são executadas.

O teste real é separado e depende de execução local explícita:

```sh
CORREIO_KEYCHAIN_TEST=1 go test -tags keychain_integration ./internal/credentials -run '^TestRealKeychainTemporaryItem$' -count=1 -v
```

Ele gera um identificador aleatório `test-...`, confirma que está ausente, grava bytes sintéticos, lê, atualiza e remove o item. Registra limpeza via `t.Cleanup`; se a limpeza falhar, informa o identificador para remoção manual. Não utiliza credenciais de e-mail. A variável de ambiente é somente a autorização do teste e nunca contém senha.

Estado: testes simulados aprovados; teste real ainda não executado. Diálogos, permissões efetivas do Keychain e compatibilidade com Expresso permanecem sem validação real.
