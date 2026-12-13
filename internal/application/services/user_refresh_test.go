package services

import (
	"context"
	"testing"

	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

func TestRefreshTokenRequiresRefreshCredential(t *testing.T) {
	jwtService := security.NewJWTService("a5-isolated-refresh-test-secret")
	service := &UserService{jwtService: jwtService}
	access, err := jwtService.GenerateAccessToken("a5-synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	if token, _, err := service.RefreshToken(context.Background(), access); err == nil || token != "" {
		t.Fatal("access credential was accepted as a refresh credential")
	}
	refresh, err := jwtService.GenerateRefreshToken("a5-synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	newAccess, _, err := service.RefreshToken(context.Background(), refresh)
	if err != nil || newAccess == "" {
		t.Fatalf("synthetic refresh credential failed: %v", err)
	}
	claims, err := jwtService.ValidateToken(newAccess)
	if err != nil || claims.TokenType != "access" {
		t.Fatal("refresh did not issue an access credential")
	}
}

func TestLogoutWithoutRevocationStoreFailsCleanly(t *testing.T) {
	jwtService := security.NewJWTService("a5-isolated-logout-test-secret")
	access, err := jwtService.GenerateAccessToken("a5-synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	service := &UserService{jwtService: jwtService}
	if err := service.Logout(context.Background(), access); err == nil {
		t.Fatal("logout claimed success without a token revocation store")
	}
}
