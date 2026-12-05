//go:build darwin && !cgo

package syncclient

import (
	"context"
	"errors"
)

func accessCredential(context.Context, string, string) (string, error) {
	return "", errors.New("macOS Keychain access requires a cgo build")
}
