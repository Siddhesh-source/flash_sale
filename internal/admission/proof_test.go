package admission

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProofNeedsTheWork(t *testing.T) {
	proof := Solve("challenge", 10)
	assert.True(t, ValidProof("challenge", proof, 10))
	assert.False(t, ValidProof("challenge", proof, 40))
	assert.False(t, ValidProof("another challenge", proof, 10), "a proof is for one challenge")
	assert.False(t, ValidProof("challenge", "", 0))
	// SHA-256("a:1") starts with 0x2b, which has two leading zero bits.
	assert.True(t, ValidProof("a", "1", 2))
	assert.False(t, ValidProof("a", "1", 3))
}
