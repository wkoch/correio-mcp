// Package cli composes local enrollment, diagnostics and the stdio MCP server.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mcpserver"
)

const Version = mcpserver.Version
const usage = `correio-mcp [--data-dir /caminho/privado] <comando>
  version
  serve
  account add --id ID --host HOST --port 993 --username LOGIN --email EMAIL
  account check --id ID
  account remove --id ID
Senha: somente terminal local sem eco. Operações compartilham o lock; cadastros alterados exigem nova sessão.
`

var errUsage = errors.New("argumentos inválidos; use correio-mcp --help")
var errAccount = errors.New("conta não cadastrada")

type Runner struct {
	Out, Err   io.Writer
	Secrets    func() (credentials.SecretStore, error)
	ReadSecret func(context.Context) ([]byte, error)
	Serve      func(context.Context, config.Config, mcpserver.Reader) error
	Inspect    func(context.Context, config.Account, credentials.SecretStore) (mail.AccountStatus, error)
}

type command struct {
	kind, dir string
	account   config.Account
}

func flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}
func parse(args []string) (command, error) {
	var c command
	global := flags("correio-mcp")
	global.StringVar(&c.dir, "data-dir", "", "diretório privado")
	if err := global.Parse(args); err != nil {
		return c, errUsage
	}
	args = global.Args()
	if len(args) == 0 {
		return c, errUsage
	}
	c.kind = args[0]
	args = args[1:]
	if c.kind == "account" {
		if len(args) == 0 {
			return c, errUsage
		}
		c.kind += " " + args[0]
		args = args[1:]
	}
	f := flags(c.kind)
	switch c.kind {
	case "version", "serve":
	case "account add":
		f.StringVar(&c.account.Host, "host", "", "servidor IMAP")
		f.IntVar(&c.account.Port, "port", 993, "porta TLS")
		f.StringVar(&c.account.Username, "username", "", "login explícito")
		f.StringVar(&c.account.Email, "email", "", "endereço")
		fallthrough
	case "account check", "account remove":
		f.StringVar(&c.account.ID, "id", "", "conta")
	default:
		return c, errUsage
	}
	if f.Parse(args) != nil || f.NArg() != 0 {
		return c, errUsage
	}
	c.account.CredentialRef = c.account.ID
	if c.kind == "account add" {
		if c.account.Validate() != nil {
			return c, errUsage
		}
	} else if c.kind == "account check" || c.kind == "account remove" {
		if mail.ValidateAccountID(c.account.ID) != nil {
			return c, errUsage
		}
	}
	if c.dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return c, errStorage
		}
		c.dir = filepath.Join(base, "correio-mcp")
	}
	return c, nil
}

func (r Runner) Run(ctx context.Context, args []string) error {
	if r.Out == nil {
		r.Out = io.Discard
	}
	if r.Err == nil {
		r.Err = io.Discard
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(r.Out, usage)
		return err
	}
	cmd, err := parse(args)
	if err != nil {
		return err
	}
	if cmd.kind == "version" {
		_, err := fmt.Fprintln(r.Out, "correio-mcp "+Version)
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var state *localState
	if cmd.kind == "serve" {
		state, err = idleState(cmd.dir)
	} else {
		lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		state, err = waitState(lockCtx, cmd.dir)
	}
	if err != nil {
		return err
	}
	defer state.Close()
	cfg, err := state.Load()
	if err != nil {
		return err
	}
	index := -1
	for i, a := range cfg.Accounts {
		if a.ID == cmd.account.ID {
			index = i
			break
		}
	}
	if cmd.kind == "account check" || cmd.kind == "account remove" {
		if index < 0 {
			return errAccount
		}
	}
	if cmd.kind == "serve" && len(cfg.Accounts) == 0 {
		return errors.New("nenhuma conta cadastrada; execute account add no terminal")
	}
	if cmd.kind == "account add" && index >= 0 && !reflect.DeepEqual(cfg.Accounts[index], cmd.account) {
		return errors.New("ID já possui outro perfil; não é permitido substituir o perfil no cadastro")
	}
	if r.Secrets == nil {
		r.Secrets = credentials.NewKeychain
	}
	secrets, err := r.Secrets()
	if err != nil {
		return credentialError(err)
	}
	switch cmd.kind {
	case "account add":
		if r.ReadSecret == nil {
			r.ReadSecret = readSecret
		}
		secret, err := r.ReadSecret(ctx)
		defer clear(secret)
		if err != nil {
			return err
		}
		if len(secret) == 0 || len(secret) > credentials.MaxSecretBytes {
			return credentials.ErrInvalidSecret
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if index < 0 {
			cfg.Accounts = append(cfg.Accounts, cmd.account)
		}
		if err := state.Save(cfg); err != nil {
			return err
		}
		if err := secrets.Set(cmd.account.ID, secret); err != nil {
			return credentialError(err)
		}
		_, err = fmt.Fprintln(r.Err, "Conta cadastrada; senha no Keychain.")
		return err
	case "account remove":
		if err := secrets.Delete(cmd.account.ID); err != nil {
			return credentialError(err)
		}
		cfg.Accounts = append(cfg.Accounts[:index], cfg.Accounts[index+1:]...)
		if err := state.Save(cfg); err != nil {
			return err
		}
		_, err = fmt.Fprintln(r.Err, "Conta removida; journal preservado.")
		return err
	case "account check":
		if r.Inspect == nil {
			r.Inspect = inspectAccount
		}
		status, err := r.Inspect(ctx, cfg.Accounts[index], secrets)
		if err != nil {
			return err
		}
		if json.NewEncoder(r.Out).Encode(status) != nil {
			return errors.New("falha ao escrever diagnóstico")
		}
		return nil
	case "serve":
		if r.Serve == nil {
			r.Serve = serve
		}
		base, err := imap.NewInspector(secrets, imap.Options{})
		if err != nil {
			return err
		}
		reader := &sessionReader{dir: cmd.dir, cfg: cfg, backend: func(j *journal.Store) backend { return base.WithJournal(j) }}
		return r.Serve(ctx, cfg, reader)
	}
	return errUsage
}
func credentialError(err error) error {
	for _, known := range []error{credentials.ErrNotFound, credentials.ErrAccessDenied, credentials.ErrInteractionRequired, credentials.ErrUnavailable, credentials.ErrCanceled, credentials.ErrUnsupported, credentials.ErrInvalidSecret} {
		if errors.Is(err, known) {
			return known
		}
	}
	return credentials.ErrKeychain
}
func inspectAccount(ctx context.Context, a config.Account, secrets credentials.SecretStore) (mail.AccountStatus, error) {
	inspector, err := imap.NewInspector(secrets, imap.Options{})
	if err != nil {
		return mail.AccountStatus{}, err
	}
	return inspector.Inspect(ctx, a)
}
func serve(ctx context.Context, cfg config.Config, reader mcpserver.Reader) error {
	return mcpserver.Run(ctx, cfg, reader)
}
