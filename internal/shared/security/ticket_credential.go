package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const ticketCredentialVersion = "OSMI1"
const rotatedTicketCredentialVersion = "OSMI2"
const buyerSupportCredentialVersion = "OSMI-SUPPORT1"

var (
	ErrInvalidTicketCredential       = errors.New("invalid ticket credential")
	ErrUnsupportedCredentialVersion  = errors.New("unsupported ticket credential version")
	ErrUnknownTicketCredentialKey    = errors.New("unknown ticket credential key")
	ErrInvalidTicketCredentialConfig = errors.New("invalid ticket credential configuration")
)

type TicketCredentialService struct {
	activeKeyID string
	signingKey  []byte
}

func NewTicketCredentialService(
	activeKeyID string,
	signingKey []byte,
) (*TicketCredentialService, error) {
	activeKeyID = strings.TrimSpace(activeKeyID)

	if activeKeyID == "" {
		return nil, fmt.Errorf(
			"%w: active key id is required",
			ErrInvalidTicketCredentialConfig,
		)
	}

	if strings.Contains(activeKeyID, ".") {
		return nil, fmt.Errorf(
			"%w: active key id cannot contain dots",
			ErrInvalidTicketCredentialConfig,
		)
	}

	if len(signingKey) < 32 {
		return nil, fmt.Errorf(
			"%w: signing key must contain at least 32 bytes",
			ErrInvalidTicketCredentialConfig,
		)
	}

	keyCopy := make([]byte, len(signingKey))
	copy(keyCopy, signingKey)

	return &TicketCredentialService{
		activeKeyID: activeKeyID,
		signingKey:  keyCopy,
	}, nil
}

func (s *TicketCredentialService) Sign(ticketPublicID string) (string, error) {
	ticketID, err := uuid.Parse(strings.TrimSpace(ticketPublicID))
	if err != nil {
		return "", fmt.Errorf(
			"%w: invalid ticket public id",
			ErrInvalidTicketCredential,
		)
	}

	payload := s.canonicalPayload(
		ticketCredentialVersion,
		s.activeKeyID,
		ticketID.String(),
	)

	signature := s.sign(payload)

	return payload + "." +
		base64.RawURLEncoding.EncodeToString(signature), nil
}

// SignFresh creates a new credential for an existing ticket after a transfer.
// The random nonce makes the signature distinct from every previous QR.
func (s *TicketCredentialService) SignFresh(ticketPublicID string) (string, error) {
	ticketID, err := uuid.Parse(strings.TrimSpace(ticketPublicID))
	if err != nil {
		return "", ErrInvalidTicketCredential
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("create ticket nonce: %w", err)
	}
	payload := rotatedTicketCredentialVersion + "." + s.activeKeyID + "." + ticketID.String() + "." + base64.RawURLEncoding.EncodeToString(nonce)
	return payload + "." + base64.RawURLEncoding.EncodeToString(s.sign(payload)), nil
}

// SignBuyerSupport signs a database alias, not a public ticket ID.
func (s *TicketCredentialService) SignBuyerSupport(alias string) (string, error) {
	id, err := uuid.Parse(alias)
	if err != nil || id == uuid.Nil || id.String() != alias {
		return "", ErrInvalidTicketCredential
	}
	payload := s.canonicalPayload(buyerSupportCredentialVersion, s.activeKeyID, alias)
	return payload + "." + base64.RawURLEncoding.EncodeToString(s.sign(payload)), nil
}

func IsBuyerSupportCredential(credential string) bool {
	return strings.HasPrefix(credential, buyerSupportCredentialVersion+".")
}

func (s *TicketCredentialService) VerifyBuyerSupport(credential string) (string, error) {
	return s.verify(credential, true)
}

func (s *TicketCredentialService) Verify(credential string) (string, error) {
	return s.verify(credential, false)
}

func (s *TicketCredentialService) verify(credential string, support bool) (string, error) {
	parts := strings.Split(strings.TrimSpace(credential), ".")

	if len(parts) != 4 && len(parts) != 5 {
		return "", ErrInvalidTicketCredential
	}

	version := parts[0]
	keyID := parts[1]
	rawTicketID := parts[2]
	rawSignature := parts[len(parts)-1]

	if (support && version != buyerSupportCredentialVersion) ||
		(!support && version != ticketCredentialVersion && version != rotatedTicketCredentialVersion) {
		return "", ErrUnsupportedCredentialVersion
	}
	if (version == rotatedTicketCredentialVersion && len(parts) != 5) ||
		(version != rotatedTicketCredentialVersion && len(parts) != 4) {
		return "", ErrInvalidTicketCredential
	}

	if keyID != s.activeKeyID {
		return "", ErrUnknownTicketCredentialKey
	}

	ticketID, err := uuid.Parse(rawTicketID)
	if err != nil {
		return "", ErrInvalidTicketCredential
	}

	if ticketID.String() != rawTicketID {
		return "", ErrInvalidTicketCredential
	}

	providedSignature, err := base64.RawURLEncoding.DecodeString(
		rawSignature,
	)
	if err != nil {
		return "", ErrInvalidTicketCredential
	}

	// HMAC-SHA256 siempre produce exactamente 32 bytes.
	if len(providedSignature) != sha256.Size {
		return "", ErrInvalidTicketCredential
	}

	// Exigimos una única representación Base64URL canónica.
	// Esto evita aceptar strings diferentes que decodifiquen
	// al mismo conjunto de bytes por bits residuales de Base64.
	canonicalSignature := base64.RawURLEncoding.EncodeToString(
		providedSignature,
	)
	if canonicalSignature != rawSignature {
		return "", ErrInvalidTicketCredential
	}

	payload := s.canonicalPayload(
		version,
		keyID,
		ticketID.String(),
	)
	if version == rotatedTicketCredentialVersion {
		nonce, err := base64.RawURLEncoding.DecodeString(parts[3])
		if err != nil || len(nonce) != 16 || base64.RawURLEncoding.EncodeToString(nonce) != parts[3] {
			return "", ErrInvalidTicketCredential
		}
		payload += "." + parts[3]
	}

	expectedSignature := s.sign(payload)

	if !hmac.Equal(expectedSignature, providedSignature) {
		return "", ErrInvalidTicketCredential
	}

	return ticketID.String(), nil
}

func (s *TicketCredentialService) canonicalPayload(
	version string,
	keyID string,
	ticketPublicID string,
) string {
	return version + "." + keyID + "." + ticketPublicID
}

func (s *TicketCredentialService) sign(payload string) []byte {
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}
