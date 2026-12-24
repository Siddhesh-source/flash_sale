package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigRefusesWeakSettings(t *testing.T) {
	good := map[string]string{
		"DATABASE_URL": "postgres://localhost/rail", "SESSION_SECRET": strings.Repeat("s", 32),
		"OPERATOR_PASSWORD": "a long password",
	}
	load := func(name, value string) error {
		_, err := loadConfig(func(key string) string {
			if key == name {
				return value
			}
			return good[key]
		})
		return err
	}
	require.NoError(t, load("", ""))
	assert.NoError(t, load("OPERATOR_PASSWORD", ""), "operators are optional")
	for name, value := range map[string]string{
		"DATABASE_URL": "", "SESSION_SECRET": "change-me-change-me-change-me-change-me",
		"OPERATOR_PASSWORD": "admin", "ADMISSION_RATE": "NaN", "PROOF_BITS": "99",
	} {
		assert.Error(t, load(name, value), name)
	}
	assert.Error(t, load("SESSION_SECRET", ""))
}
