package serviceauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"github.com/golang-jwt/jwt/v5"
	"testing"
	"time"
)

func TestCachedIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	signer := Signer{issuer: "authrail-mcp", sign: func(ctx context.Context, s string) ([]byte, error) {
		calls++
		hash := sha256.Sum256([]byte(s))
		return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	}}
	raw, err := signer.Token(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	claims := new(jwt.RegisteredClaims)
	_, err = jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithAudience("authrail-api"), jwt.WithIssuer("authrail-mcp"))
	if err != nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) != lifetime {
		t.Fatal("invalid issued token")
	}
	if second, err := signer.Token(t.Context()); err != nil || second != raw || calls != 1 {
		t.Fatal("cache miss")
	}
	signer.expires = time.Now()
	signer.sign = func(context.Context, string) ([]byte, error) { return nil, invalid }
	if token, err := signer.Token(t.Context()); err == nil || token != "" {
		t.Fatal("used expired token")
	}
}
