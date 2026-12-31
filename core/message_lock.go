package core

import "context"

type lockedOwnerKey struct{}

// WithLockedOwnerMessage marks a message sent from a device without Workbench
// control (REQ-WBA-051).
func WithLockedOwnerMessage(ctx context.Context) context.Context {
	return context.WithValue(ctx, lockedOwnerKey{}, true)
}

// IsLockedOwnerMessage reports whether ctx carries a locked remote message.
func IsLockedOwnerMessage(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(lockedOwnerKey{}).(bool)
	return v
}
