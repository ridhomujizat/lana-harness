package main

import (
	"errors"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestPeerAnswerKeepsTheReason(t *testing.T) {
	for status, want := range map[int]error{
		404: orchestration.ErrNotFound, 409: orchestration.ErrControlConflict, 403: orchestration.ErrForbidden, 400: orchestration.ErrForbidden,
	} {
		err := peerAnswer(&devices.APIError{Status: status, Code: "destination_capacity", Message: "busy"})
		var ce *orchestration.CodedError
		if !errors.Is(err, want) || !errors.As(err, &ce) || ce.Code != "destination_capacity" {
			t.Errorf("%d: %v", status, err)
		}
	}
	// The other laptop may have started the work before it broke.
	var ce *orchestration.CodedError
	if err := peerAnswer(&devices.APIError{Status: 502}); err == nil || errors.As(err, &ce) {
		t.Errorf("502: %v", err)
	}
	if peerAnswer(nil) != nil {
		t.Error("nil")
	}
}
