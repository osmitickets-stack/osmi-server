package security

import (
	"testing"

	"github.com/google/uuid"
)

func TestBuyerSupportCredentialKeepsScannerAndOwnerScopesSeparate(t *testing.T) {
	service, err := NewTicketCredentialService("isolation", []byte("synthetic-test-key-01742-not-for-deployment"))
	if err != nil {
		t.Fatal(err)
	}
	alias := uuid.NewString()
	scoped, err := service.SignBuyerSupport(alias)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := service.VerifyBuyerSupport(scoped); err != nil || got != alias {
		t.Fatal("the scanner could not verify the support alias")
	}
	if _, err = service.Verify(scoped); err == nil {
		t.Fatal("ordinary QR operations accepted a support alias")
	}
	original, err := service.Sign(alias)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.VerifyBuyerSupport(original); err == nil {
		t.Fatal("support verification accepted an ordinary QR")
	}
	if got, err := service.Verify(original); err != nil || got != alias {
		t.Fatal("the ordinary QR stopped verifying")
	}
}
