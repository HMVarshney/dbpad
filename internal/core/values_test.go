package core

import (
	"math"
	"math/big"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestNilPointersAreNull(t *testing.T) {
	for name, value := range map[string]any{
		"time": (*time.Time)(nil), "decimal": (*decimal.Decimal)(nil), "uuid": (*uuid.UUID)(nil), "big int": (*big.Int)(nil),
		"duration": (*time.Duration)(nil), "string": (*string)(nil), "pointer to nil pointer": new(*time.Time),
	} {
		if normalized := NormalizeValueBytesAsNumbers(value); normalized != nil {
			t.Errorf("%s: got %#v, want nil", name, normalized)
		}
		if normalized := NormalizeValue(value); normalized != nil {
			t.Errorf("%s (NormalizeValue): got %#v, want nil", name, normalized)
		}
	}
	containers := NormalizeValueBytesAsNumbers(map[string]*time.Time{"at": nil})
	if !reflect.DeepEqual(containers, map[string]any{"at": nil}) {
		t.Errorf("map with a nil time: got %#v", containers)
	}
}

func TestPointersNormalizeLikeTheirValue(t *testing.T) {
	moment := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	amount := decimal.RequireFromString("12.5")
	identifier := uuid.MustParse("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")
	number := int32(5)
	for _, testCase := range []struct{ pointer, value any }{{&moment, moment}, {&amount, amount}, {&identifier, identifier}, {&number, number}} {
		if got, want := NormalizeValueBytesAsNumbers(testCase.pointer), NormalizeValueBytesAsNumbers(testCase.value); got != want {
			t.Errorf("%T: got %#v, want %#v", testCase.pointer, got, want)
		}
	}
	if got := NormalizeValue(big.NewFloat(1.5)); got != "1.5" {
		t.Errorf("*big.Float: got %#v", got)
	}
	if got := NormalizeValue(float32(math.NaN())); got != "NaN" {
		t.Errorf("float32 NaN: got %#v", got)
	}
}
