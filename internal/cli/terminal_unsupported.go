//go:build !darwin

package cli

import (
	"context"
	"github.com/wkoch/correio-mcp/internal/credentials"
)

func readSecret(context.Context) ([]byte, error) { return nil, credentials.ErrUnsupported }
