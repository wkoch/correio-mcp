//go:build darwin

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"unicode/utf8"

	"github.com/wkoch/correio-mcp/internal/credentials"
	"golang.org/x/sys/unix"
)

var errTerminal = errors.New("senha exige terminal local; execute account add diretamente no terminal")

// Read only from the controlling terminal, never stdin, flags, or environment.
// Noncanonical input lets cancellation restore echo without a blocked read.
func readSecret(ctx context.Context) (secret []byte, err error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errTerminal
	}
	defer tty.Close()
	fd := int(tty.Fd())
	original, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return nil, errTerminal
	}
	quiet := *original
	quiet.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG
	quiet.Cc[unix.VMIN] = 1
	quiet.Cc[unix.VTIME] = 0
	if unix.IoctlSetTermios(fd, unix.TIOCSETAF, &quiet) != nil {
		return nil, errTerminal
	}
	buffer := make([]byte, 0, credentials.MaxSecretBytes)
	defer func() {
		clear(buffer)
		if unix.IoctlSetTermios(fd, unix.TIOCSETAF, original) != nil {
			clear(secret)
			secret = nil
			err = errTerminal
		}
		io.WriteString(tty, "\n")
	}()
	if _, err := io.WriteString(tty, "Senha: "); err != nil {
		return nil, errTerminal
	}
	var b [1]byte
	defer clear(b[:])
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var readable unix.FdSet
		if fd >= len(readable.Bits)*32 {
			return nil, errTerminal
		}
		readable.Set(fd)
		timeout := unix.Timeval{Usec: 100000}
		n, err := unix.Select(fd+1, &readable, nil, nil, &timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, errTerminal
		}
		if n == 0 {
			continue
		}

		n, err = unix.Read(fd, b[:])
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || n != 1 {
			return nil, errTerminal
		}
		switch b[0] {
		case '\r', '\n':
			if len(buffer) == 0 {
				return nil, credentials.ErrInvalidSecret
			}
			return append([]byte(nil), buffer...), nil
		case 3, 4, 26:
			return nil, context.Canceled
		case 8, 127:
			if len(buffer) > 0 {
				_, size := utf8.DecodeLastRune(buffer)
				clear(buffer[len(buffer)-size:])
				buffer = buffer[:len(buffer)-size]
			}
		case 21:
			clear(buffer)
			buffer = buffer[:0]
		default:
			if len(buffer) == credentials.MaxSecretBytes {
				return nil, credentials.ErrInvalidSecret
			}
			buffer = append(buffer, b[0])
		}
	}
}
