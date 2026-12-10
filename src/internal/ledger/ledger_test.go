package ledger

import (
	"errors"
	"math"
	"testing"
)

func TestCheckZeroSum(t *testing.T) {
	cases := []struct {
		name string
		ps   []Posting
		want error
	}{
		{"balanced", []Posting{{"a", "MXN", 100}, {"b", "MXN", -100}}, nil},
		{"unbalanced", []Posting{{"a", "MXN", 100}, {"b", "MXN", -99}}, ErrUnbalanced},
		// Zero in total but not per currency: must fail, currencies never net out (A-09).
		{"cross-currency", []Posting{{"a", "MXN", 100}, {"b", "USD", -100}}, ErrUnbalanced},
		{"single posting", []Posting{{"a", "MXN", 0}}, ErrUnbalanced},
		{"bad currency", []Posting{{"a", "mxn", 1}, {"b", "mxn", -1}}, ErrInvalidCurrency},
		{"overflow while summing", []Posting{{"a", "MXN", math.MaxInt64}, {"b", "MXN", 1}, {"c", "MXN", -1}}, ErrOverflow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := CheckZeroSum(c.ps); !errors.Is(err, c.want) && !(c.want == nil && err == nil) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

func TestAddCentsOverflow(t *testing.T) {
	if _, err := AddCents(math.MaxInt64, 1); !errors.Is(err, ErrOverflow) {
		t.Fatal("MaxInt64+1 must overflow")
	}
	if _, err := AddCents(math.MinInt64, -1); !errors.Is(err, ErrOverflow) {
		t.Fatal("MinInt64-1 must overflow")
	}
	if s, err := AddCents(-5, 3); err != nil || s != -2 {
		t.Fatalf("got %d %v", s, err)
	}
}
