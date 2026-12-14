package autoupdate

import (
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// The QA slots default to validate.DefaultQAConcurrency, take the configured
// size, and never drop below one: a pool of zero would stop every scan.
func TestApplierQAConcurrency(t *testing.T) {
	cases := []struct {
		name string
		opts []ApplierOption
		want int
	}{
		{"default", nil, validate.DefaultQAConcurrency},
		{"configured", []ApplierOption{WithApplierQAConcurrency(4)}, 4},
		{"one", []ApplierOption{WithApplierQAConcurrency(1)}, 1},
		{"zero means one", []ApplierOption{WithApplierQAConcurrency(0)}, 1},
		{"negative means one", []ApplierOption{WithApplierQAConcurrency(-3)}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewApplier(t.TempDir(), t.TempDir(), tc.opts...)
			if err != nil {
				t.Fatalf("NewApplier: %v", err)
			}
			if got := a.QAConcurrency(); got != tc.want {
				t.Errorf("QAConcurrency() = %d, want %d", got, tc.want)
			}
		})
	}
}
