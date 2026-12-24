//go:build !unix

package codeintel

import "context"

func withInstallFileLock(_ context.Context, _, _ string, fn func() error) error {
	return fn()
}
