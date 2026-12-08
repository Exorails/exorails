package auth

import (
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// NewTOTP generates a TOTP secret for a user; the returned key exposes the
// otpauth:// URL for the authenticator app and the raw secret to store
// encrypted.
func NewTOTP(email string) (*otp.Key, error) {
	return totp.Generate(totp.GenerateOpts{Issuer: "Exorails", AccountName: email, Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
}

// ValidateTOTP checks a 6-digit code against a base32 secret (±1 step).
func ValidateTOTP(code, secret string) bool {
	return totp.Validate(code, secret)
}
