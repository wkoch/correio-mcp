// Package imap provides bounded, TLS-only access to IMAP accounts.
package imap

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

var (
	ErrTLS            = &mail.ReadFailure{Code: "tls_failed", Message: "IMAP TLS negotiation or certificate validation failed", Retryable: false}
	ErrConnection     = &mail.ReadFailure{Code: "connection_failed", Message: "IMAP connection failed", Retryable: true}
	ErrAuthentication = &mail.ReadFailure{Code: "authentication_failed", Message: "IMAP authentication rejected", Retryable: false}
	ErrProtocol       = &mail.ReadFailure{Code: "protocol_failed", Message: "IMAP protocol negotiation failed", Retryable: false}
	ErrCredentials    = &mail.ReadFailure{Code: "credentials_unavailable", Message: "IMAP credential unavailable", Retryable: false}
)

// Options exposes no means of bypassing certificate or hostname verification.
type Options struct {
	Timeout time.Duration
	Journal *journal.Store
}

type accountGate struct {
	token chan struct{}
	users int
}

// Inspector must be shared by the application's handlers to serialize account
// access. Separate accounts can progress independently; each probe owns a fresh
// connection and releases it before returning.
type Inspector struct {
	secrets   credentials.SecretStore
	timeout   time.Duration
	rootCAs   *x509.CertPool // private injection for synthetic TLS tests only
	mu        sync.Mutex
	gates     map[string]*accountGate
	cursorKey [32]byte
	journal   *journal.Store
}

func NewInspector(secrets credentials.SecretStore, options Options) (*Inspector, error) {
	if secrets == nil {
		return nil, errors.New("credential store is required")
	}
	if options.Timeout < 0 {
		return nil, errors.New("IMAP timeout must be positive")
	}
	if options.Timeout == 0 {
		options.Timeout = 30 * time.Second
	}
	s := &Inspector{secrets: secrets, timeout: options.Timeout, journal: options.Journal, gates: make(map[string]*accountGate)}
	if _, err := rand.Read(s.cursorKey[:]); err != nil {
		return nil, errors.New("cursor key unavailable")
	}
	return s, nil
}

func (s *Inspector) acquire(ctx context.Context, id string) (func(), error) {
	s.mu.Lock()
	gate := s.gates[id]
	if gate == nil {
		gate = &accountGate{token: make(chan struct{}, 1)}
		s.gates[id] = gate
	}
	gate.users++
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		gate.users--
		if gate.users == 0 {
			delete(s.gates, id)
		}
	}
	select {
	case gate.token <- struct{}{}:
		return func() { <-gate.token; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// Inspect applies one deadline to queueing and all network phases. Keychain
// calls are synchronous and may require a local system dialog; their return is
// checked against the context before any network activity starts.
func (s *Inspector) Inspect(ctx context.Context, a config.Account) (mail.AccountStatus, error) {
	return s.withSession(ctx, a, nil)
}

func (s *Inspector) withSession(ctx context.Context, a config.Account, use func(context.Context, *imapclient.Client) error) (mail.AccountStatus, error) {
	empty := mail.AccountStatus{}
	if err := a.Validate(); err != nil {
		return empty, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	release, err := s.acquire(ctx, a.ID)
	if err != nil {
		return empty, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	secret, err := s.secrets.Get(a.CredentialRef)
	defer clear(secret)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		return empty, credentialError(err)
	}
	if len(secret) == 0 || len(secret) > credentials.MaxSecretBytes {
		return empty, ErrCredentials
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return empty, phaseError(ctx, err, ErrConnection)
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	conn := tls.Client(raw, &tls.Config{ServerName: a.Host, RootCAs: s.rootCAs, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(ctx); err != nil {
		return empty, phaseError(ctx, err, ErrTLS)
	}
	// No DebugWriter or raw-response logger is installed, including during greeting.
	client := imapclient.New(conn, &imapclient.Options{})
	defer func() { _ = raw.Close(); _ = client.Close() }()
	if err := client.WaitGreeting(); err != nil {
		return empty, phaseError(ctx, err, ErrProtocol)
	}
	if client.State() != protocol.ConnStateNotAuthenticated {
		return empty, ErrProtocol
	}
	caps, err := client.Capability().Wait()
	if err != nil {
		return empty, phaseError(ctx, err, ErrProtocol)
	}
	if !validCapabilities(caps) {
		return empty, ErrProtocol
	}
	if caps.Has(protocol.CapLoginDisabled) {
		return empty, ErrAuthentication
	}
	err = client.Login(a.Username, string(secret)).Wait()
	clear(secret)
	if err != nil {
		var status *protocol.Error
		if errors.As(err, &status) {
			return empty, phaseError(ctx, err, ErrAuthentication)
		}
		return empty, phaseError(ctx, err, ErrConnection)
	}
	// Capabilities can change after authentication; never report only the greeting.
	caps, err = client.Capability().Wait()
	if err != nil {
		return empty, phaseError(ctx, err, ErrProtocol)
	}
	if !validCapabilities(caps) {
		return empty, ErrProtocol
	}
	status := mail.AccountStatus{AccountID: a.ID, Connected: true, TLSVersion: tls.VersionName(conn.ConnectionState().Version), Capabilities: make([]string, 0, len(caps))}
	for cap := range caps {
		status.Capabilities = append(status.Capabilities, strings.ToUpper(string(cap)))
	}
	sort.Strings(status.Capabilities)
	// Check explicit advertisement, without inferring extensions from IMAP4rev2.
	for _, cap := range status.Capabilities {
		switch cap {
		case "MOVE":
			status.UIDMoveAdvertised = true
		case "UIDPLUS":
			status.UIDPlusAdvertised = true
		}
	}
	if use != nil {
		if err := use(ctx, client); err != nil {
			return empty, err
		}
	}
	if err := client.Logout().Wait(); err != nil {
		return empty, phaseError(ctx, err, ErrConnection)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return status, nil
}

func phaseError(ctx context.Context, err, fallback error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return context.DeadlineExceeded
	}
	// Never wrap raw server text or network error messages in user-facing errors.
	return fallback
}

func credentialError(err error) error {
	for _, known := range []error{credentials.ErrNotFound, credentials.ErrAccessDenied, credentials.ErrInteractionRequired, credentials.ErrUnavailable, credentials.ErrCanceled, credentials.ErrUnsupported, credentials.ErrKeychain} {
		if errors.Is(err, known) {
			return errors.Join(ErrCredentials, known)
		}
	}
	return ErrCredentials
}

func validCapabilities(caps protocol.CapSet) bool {
	return caps.Has(protocol.CapIMAP4rev1) || caps.Has(protocol.CapIMAP4rev2)
}

// WithJournal creates an operation-scoped adapter while retaining this session's
// cursor authentication key. The caller holds the journal lock for its entire use.
func (s *Inspector) WithJournal(j *journal.Store) *Inspector {
	return &Inspector{secrets: s.secrets, timeout: s.timeout, rootCAs: s.rootCAs,
		cursorKey: s.cursorKey, journal: j, gates: make(map[string]*accountGate)}
}
