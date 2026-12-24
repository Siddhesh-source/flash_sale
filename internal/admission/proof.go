// Package admission makes joining a queue cost a little work, so that joining
// thousands of times costs a lot.
package admission

import (
	"crypto/sha256"
	"math/bits"
	"strconv"
)

// ValidProof reports whether SHA-256(challenge + ":" + proof) starts with
// enough zero bits. Each extra bit doubles the work.
func ValidProof(challenge, proof string, difficulty int) bool {
	sum := sha256.Sum256([]byte(challenge + ":" + proof))
	zeros := 0
	for _, b := range sum {
		zeros += bits.LeadingZeros8(b)
		if b != 0 {
			break
		}
	}
	return proof != "" && zeros >= difficulty
}

// Solve finds a proof by trying numbers in turn.
func Solve(challenge string, difficulty int) string {
	for n := 0; ; n++ {
		if proof := strconv.Itoa(n); ValidProof(challenge, proof, difficulty) {
			return proof
		}
	}
}
