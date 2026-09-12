package imap

import (
	"context"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// copyAndRemove never pipelines the writes. In particular, no source deletion
// is permitted until COPYUID is durable and the destination has been verified.
// nil data with nil error means an uncertain item which requires reconciliation.
func copyAndRemove(ctx context.Context, c *imapclient.Client, item mail.MoveItem, validity uint32, result *mail.MoveResult, checkpoint func() error) (*imapclient.MoveData, error) {
	uids := protocol.UIDSetNum(protocol.UID(item.Reference.UID))
	result.Status, result.Code = "uncertain", "copy_not_verified"
	if err := checkpoint(); err != nil {
		return nil, err
	}
	copied, err := c.Copy(uids, item.Destination).Wait()
	if err != nil {
		return nil, err
	}
	src, srcOK := singleUID(copied.SourceUIDs)
	dst, dstOK := singleUID(copied.DestUIDs)
	if !srcOK || !dstOK || src != item.Reference.UID || copied.UIDValidity == 0 || copied.UIDValidity != validity {
		result.Code = "destination_not_verified"
		return nil, nil
	}
	result.Destination = &mail.Reference{AccountID: item.Reference.AccountID, Folder: item.Destination, UIDValidity: copied.UIDValidity, UID: dst}
	result.Code = "copy_mapped"
	if err := checkpoint(); err != nil {
		return nil, err
	}
	box, err := c.Select(item.Destination, &protocol.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return nil, err
	}
	if box.UIDValidity != copied.UIDValidity {
		result.Code = "destination_changed"
		return nil, nil
	}
	_, found, err := fetchFlags(ctx, c, dst)
	if err != nil {
		return nil, err
	}
	if !found {
		result.Code = "destination_missing"
		return nil, nil
	}
	box, err = c.Select(item.Reference.Folder, nil).Wait()
	if err != nil {
		return nil, err
	}
	if box.UIDValidity != item.Reference.UIDValidity {
		result.Code = "stale_reference"
		return nil, nil
	}
	flags, found, err := fetchFlags(ctx, c, item.Reference.UID)
	if err != nil {
		return nil, err
	}
	if !found {
		result.Code = "source_disappeared"
		return nil, nil
	}
	if _, ok := c.Caps()[protocol.CapUIDPlus]; !ok {
		result.Code = "safe_move_unavailable"
		return nil, nil
	}
	if !hasPermanentFlag(box.PermanentFlags, string(protocol.FlagDeleted)) {
		result.Code = "unsupported_flags"
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !containsFlag(flags, string(protocol.FlagDeleted)) {
		result.Code = "delete_not_verified"
		if err := checkpoint(); err != nil {
			return nil, err
		}
		cmd := c.Store(uids, &protocol.StoreFlags{Op: protocol.StoreFlagsAdd, Silent: true, Flags: []protocol.Flag{protocol.FlagDeleted}}, nil)
		for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
			if _, err := collectMetadata(c, msg); err != nil {
				return nil, err
			}
		}
		if err := cmd.Close(); err != nil {
			return nil, err
		}
		flags, found, err = fetchFlags(ctx, c, item.Reference.UID)
		if err != nil {
			return nil, err
		}
		if !found || !containsFlag(flags, string(protocol.FlagDeleted)) {
			return nil, nil
		}
	}
	if _, ok := c.Caps()[protocol.CapUIDPlus]; !ok {
		result.Code = "safe_move_unavailable"
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result.Code = "expunge_not_verified"
	if err := checkpoint(); err != nil {
		return nil, err
	}
	// Unlike Client.Move's automatic fallback, this API always sends UID EXPUNGE.
	if err := c.UIDExpunge(uids).Close(); err != nil {
		return nil, err
	}
	return &imapclient.MoveData{UIDValidity: copied.UIDValidity, SourceUIDs: copied.SourceUIDs, DestUIDs: copied.DestUIDs}, nil
}
