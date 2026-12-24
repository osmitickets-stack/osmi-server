package services

import (
	"crypto/rand"
	"encoding/base64"

	"github.com/google/uuid"
)

func testCheckoutAttemptID() string { return uuid.NewString() }

func testCheckoutProof() string {
	var proof [32]byte
	if _, err := rand.Read(proof[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(proof[:])
}
