package postgres

import (
	"errors"
	"math"
	"testing"

	"telesrv/internal/domain"
)

// Out-of-int32 ids are rejected instead of silently truncated into the int32 the
// storage column holds.
func TestFeedFilterIDsToInt32RejectsOutOfRange(t *testing.T) {
	if _, err := feedFilterIDsToInt32([]int{math.MaxInt32 + 1}); !errors.Is(err, domain.ErrFeedInvalid) {
		t.Fatalf("err = %v, want ErrFeedInvalid", err)
	}
	if _, err := feedFilterIDsToInt32([]int{math.MinInt32 - 1}); !errors.Is(err, domain.ErrFeedInvalid) {
		t.Fatalf("err = %v, want ErrFeedInvalid", err)
	}
	out, err := feedFilterIDsToInt32([]int{0, 2})
	if err != nil || len(out) != 2 || out[0] != 0 || out[1] != 2 {
		t.Fatalf("out = %v err = %v, want [0 2]", out, err)
	}
}
