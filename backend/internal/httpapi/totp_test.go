package httpapi

import (
	"time"

	"github.com/pquerna/otp/totp"
)

// totpGenerate produces the current code for a secret (test helper).
func totpGenerate(secret string, at time.Time) (string, error) {
	return totp.GenerateCode(secret, at)
}
