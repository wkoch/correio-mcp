//go:build darwin

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestTerminalHelper(t *testing.T) {
	if os.Getenv("CORREIO_TERMINAL_HELPER") != "1" {
		return
	}
	defer time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	secret, err := readSecret(ctx)
	defer clear(secret)
	if err != nil {
		fmt.Fprintln(os.Stdout, "READ_CANCELED", err)
		return
	}
	if string(secret) != "synthetic-password" {
		t.Fatal("unexpected synthetic password")
	}
	fmt.Fprintln(os.Stdout, "READ_OK")
}

func TestTerminalNoEchoAndRestore(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("python3 required for synthetic PTY test")
	}
	script := `
import os, pty, select, subprocess, sys, termios, time
for value, expected in [(b'synthetic-password\n', b'READ_OK'), (b'\x03', b'READ_CANCELED'), (None, b'READ_CANCELED')]:
    master, slave = pty.openpty()
    before = termios.tcgetattr(slave)
    def session():
        os.setsid()
        import fcntl
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)
    env = dict(os.environ, CORREIO_TERMINAL_HELPER='1')
    child = subprocess.Popen([sys.argv[1], '-test.run=^TestTerminalHelper$'], stdin=slave, stdout=slave, stderr=slave, env=env, preexec_fn=session)
    output = b''
    deadline = time.monotonic()+8
    while b'Senha: ' not in output and child.poll() is None and time.monotonic()<deadline:
        if select.select([master], [], [], .1)[0]: output += os.read(master, 4096)
    assert b'Senha: ' in output, output
    assert not termios.tcgetattr(slave)[3] & termios.ECHO, ('echo remained enabled', output, child.poll())
    if value is not None: os.write(master, value)
    while expected not in output and child.poll() is None and time.monotonic()<deadline:
        if select.select([master], [], [], .1)[0]: output += os.read(master, 4096)
    assert expected in output and b'synthetic-password' not in output, output
    assert termios.tcgetattr(slave)==before, 'terminal attributes not restored'
    deadline = time.monotonic()+5
    while child.poll() is None and time.monotonic()<deadline:
        if select.select([master], [], [], .1)[0]: os.read(master, 4096)
    child.wait(timeout=1)
    assert child.returncode==0, output
    os.close(master); os.close(slave)
`
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-c", script, os.Args[0])
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("PTY: %v %s", err, out)
	}
}
