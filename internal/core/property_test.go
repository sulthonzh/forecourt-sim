// SPDX-License-Identifier: Apache-2.0
package core

import (
	"math/rand"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// TestAmountRoundingProperties holds the pricing formula to its algebra
// over random inputs (audit round 2, finding 11: the money path is
// integer minor units only; the formula is round half up).
func TestAmountRoundingProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(2027))
	for i := 0; i < 20000; i++ {
		price := contract.MinorUnits(1 + rng.Int63n(1_000_000))
		ml := contract.VolumeML(1 + rng.Int63n(1_000_000_000))
		got := Amount(price, ml)
		exact := price * contract.MinorUnits(ml)
		floor, rem := exact/1000, exact%1000
		want := floor
		if rem >= 500 {
			want++
		}
		if got != want {
			t.Fatalf("Amount(%d, %d) = %d, want half-up %d", price, ml, got, want)
		}
		if next := Amount(price, ml+1); next < got {
			t.Fatalf("Amount must be monotone in volume: price %d ml %d", price, ml)
		}
	}
}

// TestImpliedVolumeNearExact pins the preset clamp's mirror: the implied
// volume stays within one price unit of the exact ratio. The exact
// round trip does NOT hold in general (price 10000, amount 100001:
// implied 10000 mL prices back to 100000), which is why the amount
// preset path sets the amount directly instead of round-tripping.
func TestImpliedVolumeNearExact(t *testing.T) {
	rng := rand.New(rand.NewSource(2028))
	for i := 0; i < 20000; i++ {
		price := contract.MinorUnits(1 + rng.Int63n(1_000_000))
		amount := contract.MinorUnits(1 + rng.Int63n(1_000_000_000))
		iv := ImpliedVolume(amount, price)
		p := contract.MinorUnits(iv) * price
		a := amount * 1000
		if p < a-price || p > a+price {
			t.Fatalf("ImpliedVolume(%d, %d) = %d is not within one price unit of the exact ratio", amount, price, iv)
		}
	}
}
