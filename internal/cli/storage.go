package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"golang.org/x/sys/unix"
)

var errStorage = errors.New("diretório/configuração indisponível; exige diretório 0700 e arquivo 0600 privados, sem symlink")

type localState struct {
	dir     string
	journal *journal.Store
}

// Directory validation is also used by idle MCP sessions, without opening the journal.
func idleState(dir string) (*localState, error) {
	if !filepath.IsAbs(dir) {
		return nil, errStorage
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, errStorage
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0777 != 0700 || int(st.Uid) != os.Getuid() {
		return nil, errStorage
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, errStorage
	}
	return &localState{dir: canonical}, nil
}
func openState(dir string) (*localState, error) {
	s, err := idleState(dir)
	if err != nil {
		return nil, err
	}
	s.journal, err = journal.Open(filepath.Join(s.dir, "journal"))
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Retry only contention. Never recover records until the exclusive lock is held.
func waitState(ctx context.Context, dir string) (*localState, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s, err := openState(dir)
		if !errors.Is(err, journal.ErrLocked) {
			return s, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
func (s *localState) Close() error {
	if s.journal == nil {
		return nil
	}
	return s.journal.Close()
}
func (s *localState) configFile() (*os.File, error) {
	fd, err := unix.Open(filepath.Join(s.dir, "config.json"), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, errStorage
	}
	f := os.NewFile(uintptr(fd), "config.json")
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		f.Close()
		return nil, errStorage
	}
	return f, nil
}
func (s *localState) Load() (config.Config, error) {
	f, err := s.configFile()
	if errors.Is(err, os.ErrNotExist) {
		return config.Config{Limits: config.DefaultLimits()}, nil
	}
	if err != nil {
		return config.Config{}, err
	}
	defer f.Close()
	return config.Decode(f)
}
func (s *localState) Save(cfg config.Config) error {
	if len(cfg.Accounts) > 0 {
		if err := cfg.Validate(); err != nil {
			return err
		}
	} else if err := cfg.Limits.Validate(); err != nil {
		return err
	}
	// Refuse to replace unsafe existing files as well as refusing to read them.
	f, err := s.configFile()
	if err == nil {
		f.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(s.dir, "config.json")
	if len(cfg.Accounts) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errStorage
		}
		return syncDirectory(s.dir)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil || len(raw)+1 > config.MaxConfigBytes {
		return errStorage
	}
	temp, err := os.CreateTemp(s.dir, ".config-")
	if err != nil {
		return errStorage
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(append(raw, '\n')); err != nil {
		temp.Close()
		return errStorage
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return errStorage
	}
	if err := temp.Close(); err != nil {
		return errStorage
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return errStorage
	}
	return syncDirectory(s.dir)
}
func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return errStorage
	}
	defer f.Close()
	if f.Sync() != nil {
		return errStorage
	}
	return nil
}
