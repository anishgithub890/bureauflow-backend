package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

var errKeysUnavailable = errors.New("signing keys are unavailable")

// outageDetector notes when keys could not be fetched while checking one token. The
// verifier itself reports this like a wrong signature, without an error type to match.
type outageDetector struct {
	oidc.KeySet
	outage error
}

// VerifySignature implements oidc.KeySet.
func (d *outageDetector) VerifySignature(ctx context.Context, jwt string) ([]byte, error) {
	payload, err := d.KeySet.VerifySignature(ctx, jwt)
	if err != nil && strings.HasPrefix(err.Error(), "fetching keys") {
		d.outage = err
	}
	return payload, err
}
