package mirror

import (
	"context"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// BindAccount prevents a reused profile ID from attaching observations to a
// different remote mailbox. Only a hash of non-secret connection identity is kept.
func (s *Store) BindAccount(ctx context.Context, a config.Account) error {
	if mail.ValidateAccountID(a.ID) != nil {
		return ErrInput
	}
	fingerprint := hash(encode(struct {
		Host, Username string
		Port           int
	}{a.Host, a.Username, a.Port}))
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "INSERT OR IGNORE INTO accounts(id) VALUES(?)", a.ID); e != nil {
		return e
	}
	var prior string
	if e = tx.QueryRowContext(ctx, "SELECT remote_key FROM accounts WHERE id=?", a.ID).Scan(&prior); e != nil {
		return e
	}
	if prior != "" && prior != fingerprint {
		return ErrInput
	}
	if _, e = tx.ExecContext(ctx, "UPDATE accounts SET remote_key=? WHERE id=?", fingerprint, a.ID); e != nil {
		return e
	}
	return tx.Commit()
}
