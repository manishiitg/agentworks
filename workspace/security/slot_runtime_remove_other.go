//go:build !linux

package security

import (
	"context"
	"fmt"
)

// RemoveSlotChatRuntime is Linux-only: slot accounts exist only there.
func RemoveSlotChatRuntime(context.Context, string, string) error {
	return fmt.Errorf("slot accounts exist only on Linux")
}
