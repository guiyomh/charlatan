// Package seed derives independent, reproducible random generators from a
// global seed and the identity of what is being generated.
//
// Deriving one generator per (table, column, row) means that adding a
// table, a column or a block never changes the values generated elsewhere.
package seed

import (
	"hash/fnv"
	"math/rand/v2"
)

// Default is the seed used when none is given.
const Default uint64 = 42

// Source returns a PCG source for the given identity.
func Source(seed uint64, table, key string, index int) *rand.PCG {
	h := fnv.New64a()
	_, _ = h.Write([]byte(table))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))

	a := splitmix(seed ^ h.Sum64())
	b := splitmix(a + uint64(index)) //nolint:gosec // G115: a row index is never negative
	c := splitmix(b ^ 0x9e3779b97f4a7c15)

	return rand.NewPCG(b, c)
}

// Rand returns a generator for the given identity.
func Rand(seed uint64, table, key string, index int) *rand.Rand {
	return rand.New(Source(seed, table, key, index))
}

// splitmix is the SplitMix64 finalizer: it spreads close inputs far apart.
func splitmix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb

	return x ^ (x >> 31)
}
