//go:build !darwin || !cgo

package onepassword

import (
	"context"
	"errors"

	op "github.com/1password/onepassword-sdk-go"
)

func desktopClient(ctx context.Context, version, account string) (api, error) {
	return newSDK(ctx, version, op.WithDesktopAppIntegration(account))
}

var errNoSessions = errors.New("shared desktop sessions require macOS with cgo")

func ServeSession(version string) error { return errNoSessions }
func Lock() error                       { return errNoSessions }
