package keycloak_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Both realm files are edited by hand, so the local one must not promise what production lacks.
func TestPeopleCanResetAForgottenPassword(t *testing.T) {
	for _, setup := range []string{"docker", "production"} {
		t.Run(setup, func(t *testing.T) {
			content, err := os.ReadFile("../../infrastructure/" + setup + "/keycloak/bureauflow-realm.json")
			require.NoError(t, err)
			var realm struct {
				ResetPasswordAllowed bool `json:"resetPasswordAllowed"`
				VerifyEmail          bool `json:"verifyEmail"`
				BruteForceProtected  bool `json:"bruteForceProtected"`
			}
			require.NoError(t, json.Unmarshal(content, &realm))
			assert.True(t, realm.ResetPasswordAllowed, "shows \"Forgot your password?\"")
			assert.True(t, realm.VerifyEmail, "the reset link must go to a confirmed address")
			assert.True(t, realm.BruteForceProtected)
		})
	}
}
