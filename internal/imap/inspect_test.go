package imap

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
)

type fakeSecrets struct {
	calls atomic.Int32
	err   error
}

func (s *fakeSecrets) Get(string) ([]byte, error) {
	s.calls.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	return []byte("synthetic-password"), nil
}
func (*fakeSecrets) Set(string, []byte) error { return errors.New("unused") }
func (*fakeSecrets) Delete(string) error      { return errors.New("unused") }

// All certificates and passwords are synthetic and generated/used only locally.
func localServer(t *testing.T, script func(net.Conn), certificateNames ...string) (config.Account, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic IMAP"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if len(certificateNames) > 0 {
		template.IPAddresses = nil
		template.DNSNames = certificateNames
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	connections := map[net.Conn]bool{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			connections[conn] = true
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				script(conn)
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		mu.Lock()
		for c := range connections {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	_, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	return config.Account{ID: "work", Host: "127.0.0.1", Port: port, Username: "explicit@example.test", Email: "mail@example.test", CredentialRef: "work"}, roots
}

// Scripted protocol peer tests the real library and TLS socket, not a fake client.
func serveCommands(t *testing.T, conn net.Conn, loginReply, postCaps string, onLogin func()) {
	t.Helper()
	_, _ = io.WriteString(conn, "* OK [CAPABILITY IMAP4rev1] synthetic ready\r\n")
	reader := bufio.NewReader(conn)
	loggedIn := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			return
		}
		tag, command := parts[0], parts[1]
		switch command {
		case "CAPABILITY":
			caps := "IMAP4rev1"
			if loggedIn {
				caps = postCaps
			}
			fmt.Fprintf(conn, "* CAPABILITY %s\r\n%s OK capabilities\r\n", caps, tag)
		case "LOGIN":
			if !strings.Contains(line, "explicit@example.test") || !strings.Contains(line, "synthetic-password") {
				t.Error("explicit login or synthetic password was not preserved")
			}
			if onLogin != nil {
				onLogin()
			}
			if loginReply == "disconnect" {
				return
			}
			if loginReply == "stall" {
				_, _ = io.Copy(io.Discard, reader)
				return
			}
			fmt.Fprintf(conn, "%s %s\r\n", tag, loginReply)
			loggedIn = strings.HasPrefix(loginReply, "OK")
		case "LOGOUT":
			fmt.Fprintf(conn, "* BYE closing\r\n%s OK logout\r\n", tag)
			return
		default:
			t.Errorf("unexpected IMAP command %s", command)
			return
		}
	}
}

func TestInspectAuthenticatesAndRefreshesCapabilities(t *testing.T) {
	closed := make(chan struct{})
	a, roots := localServer(t, func(c net.Conn) {
		defer close(closed)
		serveCommands(t, c, "OK logged in", "IMAP4rev1 MOVE UIDPLUS", nil)
	})
	secrets := &fakeSecrets{}
	inspector, err := NewInspector(secrets, Options{})
	if err != nil {
		t.Fatal(err)
	}
	inspector.rootCAs = roots
	status, err := inspector.Inspect(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if status.AccountID != "work" || !status.Connected || status.TLSVersion == "" || !reflect.DeepEqual(status.Capabilities, []string{"IMAP4REV1", "MOVE", "UIDPLUS"}) {
		t.Fatalf("wrong status: %+v", status)
	}
	if !status.UIDMoveAdvertised || !status.UIDPlusAdvertised {
		t.Fatal("post-login capabilities not reflected")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("connection not closed")
	}
	if secrets.calls.Load() != 1 {
		t.Fatal("unexpected credential reads")
	}
}

func TestInspectRejectsUntrustedCertificate(t *testing.T) {
	a, _ := localServer(t, func(c net.Conn) { _, _ = io.WriteString(c, "* OK synthetic\r\n") })
	inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
	if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, ErrTLS) {
		t.Fatalf("expected TLS rejection: %v", err)
	}
}

func TestInspectRedactsAuthenticationFailureAndDetectsDisconnect(t *testing.T) {
	for _, tt := range []struct {
		reply string
		want  error
	}{{"NO synthetic-password rejected", ErrAuthentication}, {"disconnect", ErrConnection}} {
		t.Run(tt.reply, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) { serveCommands(t, c, tt.reply, "IMAP4rev1", nil) })
			inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
			inspector.rootCAs = roots
			_, err := inspector.Inspect(context.Background(), a)
			if !errors.Is(err, tt.want) {
				t.Fatalf("wrong error: %v", err)
			}
			if strings.Contains(err.Error(), "synthetic-password") {
				t.Fatal("server response leaked")
			}
		})
	}
}

func TestInspectTimesOutDuringGreetingAndLogin(t *testing.T) {
	for _, phase := range []string{"greeting", "login"} {
		t.Run(phase, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) {
				if phase == "greeting" {
					_, _ = io.Copy(io.Discard, c)
					return
				}
				serveCommands(t, c, "stall", "IMAP4rev1", nil)
			})
			inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: 100 * time.Millisecond})
			inspector.rootCAs = roots
			started := time.Now()
			_, err := inspector.Inspect(context.Background(), a)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wrong timeout: %v", err)
			}
			if time.Since(started) > time.Second {
				t.Fatal("timeout did not close blocked socket")
			}
		})
	}
}

func TestInspectCancellationAndPerAccountSerialization(t *testing.T) {
	login := make(chan struct{}, 2)
	a, roots := localServer(t, func(c net.Conn) { serveCommands(t, c, "stall", "IMAP4rev1", func() { login <- struct{}{} }) })
	secrets := &fakeSecrets{}
	inspector, _ := NewInspector(secrets, Options{Timeout: 2 * time.Second})
	inspector.rootCAs = roots
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := inspector.Inspect(ctx, a); finished <- err }()
	select {
	case <-login:
	case <-time.After(time.Second):
		t.Fatal("login did not start")
	}
	queued, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	if _, err := inspector.Inspect(queued, a); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued call: %v", err)
	}
	if secrets.calls.Load() != 1 {
		t.Fatal("second operation entered same account")
	}
	other := a
	other.ID = "personal"
	other.CredentialRef = "personal"
	otherCtx, otherCancel := context.WithCancel(context.Background())
	defer otherCancel()
	otherFinished := make(chan error, 1)
	go func() { _, err := inspector.Inspect(otherCtx, other); otherFinished <- err }()
	select {
	case <-login:
	case <-time.After(time.Second):
		t.Fatal("other account blocked")
	}
	otherCancel()
	cancel()
	for _, done := range []chan error{finished, otherFinished} {
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("cancel did not release connection")
		}
	}
}

func TestInspectValidationAndMissingCredentials(t *testing.T) {
	secrets := &fakeSecrets{err: credentials.ErrNotFound}
	inspector, _ := NewInspector(secrets, Options{})
	if _, err := inspector.Inspect(context.Background(), config.Account{}); err == nil {
		t.Fatal("invalid account accepted")
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("invalid account reached credential store")
	}
	a := config.Account{ID: "work", Host: "imap.example.test", Port: 993, Username: "explicit@example.test", Email: "mail@example.test", CredentialRef: "work"}
	if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, credentials.ErrNotFound) {
		t.Fatalf("missing credential: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := inspector.Inspect(canceled, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled request: %v", err)
	}
	if secrets.calls.Load() != 1 {
		t.Fatal("canceled request read credential")
	}
}

func TestInspectRejectsWrongHostname(t *testing.T) {
	a, roots := localServer(t, func(c net.Conn) { _, _ = io.WriteString(c, "* OK synthetic\r\n") }, "other.example.test")
	inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
	inspector.rootCAs = roots
	if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, ErrTLS) {
		t.Fatalf("hostname was not validated: %v", err)
	}
}

func TestInspectTimesOutDuringTLSHandshake(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(time.Second))
		_, _ = io.Copy(io.Discard, c)
	}()
	_, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	a := config.Account{ID: "work", Host: "127.0.0.1", Port: port, Username: "explicit@example.test", Email: "mail@example.test", CredentialRef: "work"}
	inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: 100 * time.Millisecond})
	if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("handshake timeout: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("handshake timeout left connection open")
	}
}

func TestInspectOnlyReportsExplicitExtensions(t *testing.T) {
	for _, tt := range []struct {
		caps    string
		uidPlus bool
	}{{"IMAP4rev1", false}, {"IMAP4rev1 UIDPLUS", true}, {"IMAP4rev2", false}} {
		t.Run(tt.caps, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) { serveCommands(t, c, "OK logged in", tt.caps, nil) })
			inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
			inspector.rootCAs = roots
			status, err := inspector.Inspect(context.Background(), a)
			if err != nil {
				t.Fatal(err)
			}
			if status.UIDMoveAdvertised || status.UIDPlusAdvertised != tt.uidPlus {
				t.Fatal("unadvertised extension reported")
			}
		})
	}
}

func TestInspectRejectsMissingProtocolCapability(t *testing.T) {
	a, roots := localServer(t, func(c net.Conn) { serveCommands(t, c, "OK logged in", "MOVE UIDPLUS", nil) })
	inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
	inspector.rootCAs = roots
	if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, ErrProtocol) {
		t.Fatalf("invalid capability response accepted: %v", err)
	}
}

func TestInspectDoesNotLogMalformedGreeting(t *testing.T) {
	if os.Getenv("CORREIO_IMAP_REDACTION_HELPER") == "1" {
		a, roots := localServer(t, func(c net.Conn) { _, _ = io.WriteString(c, "* INVALID synthetic-private-server-text\r\n") })
		inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
		inspector.rootCAs = roots
		if _, err := inspector.Inspect(context.Background(), a); !errors.Is(err, ErrProtocol) {
			t.Fatalf("wrong greeting error: %v", err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInspectDoesNotLogMalformedGreeting$")
	command.Env = append(os.Environ(), "CORREIO_IMAP_REDACTION_HELPER=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("redaction helper failed: %v; %s", err, output)
	}
	if strings.Contains(string(output), "synthetic-private-server-text") {
		t.Fatal("raw greeting leaked to stdout/stderr")
	}
}

func TestInspectRejectsPreauthAndDisabledLogin(t *testing.T) {
	for _, greeting := range []string{"* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n", "* OK [CAPABILITY IMAP4rev1 LOGINDISABLED] ready\r\n"} {
		t.Run(strings.Fields(greeting)[1], func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) {
				_, _ = io.WriteString(c, greeting)
				reader := bufio.NewReader(c)
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					fields := strings.Fields(line)
					if len(fields) < 2 {
						return
					}
					if fields[1] != "CAPABILITY" {
						t.Error("unexpected command before authentication rejected")
						return
					}
					fmt.Fprintf(c, "* CAPABILITY IMAP4rev1 LOGINDISABLED\r\n%s OK capabilities\r\n", fields[0])
				}
			})
			inspector, _ := NewInspector(&fakeSecrets{}, Options{Timeout: time.Second})
			inspector.rootCAs = roots
			_, err := inspector.Inspect(context.Background(), a)
			expected := ErrAuthentication
			if strings.Contains(greeting, "PREAUTH") {
				expected = ErrProtocol
			}
			if !errors.Is(err, expected) {
				t.Fatalf("unexpected greeting result: %v", err)
			}
		})
	}
}
