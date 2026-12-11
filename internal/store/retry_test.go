package store

import (
	"errors"
	"testing"
)

func TestRetryBusyRetriesLockErrors(t *testing.T) {
	calls := 0
	err := retryBusy(func() error {
		calls++
		if calls < 3 {
			return errors.New("database is locked (5) (SQLITE_BUSY)")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestRetryBusyDoesNotRetryOtherErrors(t *testing.T) {
	calls := 0
	want := errors.New("constraint failed")
	err := retryBusy(func() error {
		calls++
		return want
	})
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
