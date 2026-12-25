package services

import (
	"context"
	"testing"

	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

type refreshUserRepository struct {
	repository.UserRepository
	user *entities.User
}

func (r refreshUserRepository) GetByPublicID(context.Context, string) (*entities.User, error) {
	return r.user, nil
}

func TestRefreshTokenRequiresRefreshCredential(t *testing.T) {
	jwtService := security.NewJWTService("a5-isolated-refresh-test-secret")
	user := &entities.User{IsActive: true}
	service := &UserService{jwtService: jwtService, userRepo: refreshUserRepository{user: user}}
	access, _, err := jwtService.GenerateAccessToken("a5-synthetic-user")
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
	newAccess, expiry, err := service.RefreshToken(context.Background(), refresh)
	if err != nil || newAccess == "" {
		t.Fatalf("synthetic refresh credential failed: %v", err)
	}
	claims, err := jwtService.ValidateToken(newAccess)
	if err != nil || claims.TokenType != "access" || claims.ID == "" || !expiry.Equal(claims.ExpiresAt.Time) || newAccess == access {
		t.Fatal("refresh did not issue an access credential")
	}
	user.IsActive = false
	if token, _, err := service.RefreshToken(context.Background(), refresh); err == nil || token != "" {
		t.Fatal("inactive user renewed their session")
	}
}

func TestLogoutWithoutRevocationStoreFailsCleanly(t *testing.T) {
	jwtService := security.NewJWTService("a5-isolated-logout-test-secret")
	access, _, err := jwtService.GenerateAccessToken("a5-synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	service := &UserService{jwtService: jwtService}
	if err := service.Logout(context.Background(), access); err == nil {
		t.Fatal("logout claimed success without a token revocation store")
	}
}
