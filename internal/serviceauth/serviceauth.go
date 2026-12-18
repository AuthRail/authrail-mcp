// Package serviceauth authenticates private service calls independently of user grants.
package serviceauth

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/golang-jwt/jwt/v5"
)

const lifetime = 5 * time.Minute

var invalid = errors.New("invalid service identity")

type Signer struct {
	mu      sync.Mutex
	issuer  string
	sign    func(context.Context, string) ([]byte, error)
	cached  string
	expires time.Time
}

func New(ctx context.Context, issuer, key string) (*Signer, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil || key == "" || cfg.Region == "" {
		return nil, invalid
	}
	client := kms.NewFromConfig(cfg)
	return &Signer{issuer: issuer, sign: func(ctx context.Context, message string) ([]byte, error) {
		result, err := client.Sign(ctx, &kms.SignInput{KeyId: aws.String(key), Message: []byte(message), MessageType: types.MessageTypeRaw, SigningAlgorithm: types.SigningAlgorithmSpecRsassaPkcs1V15Sha256})
		if err != nil || len(result.Signature) == 0 {
			return nil, invalid
		}
		return result.Signature, nil
	}}, nil
}

func (s *Signer) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.Add(30 * time.Second).Before(s.expires) {
		return s.cached, nil
	}
	expiry := now.Add(lifetime)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: s.issuer, Audience: jwt.ClaimStrings{"authrail-api"}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expiry),
	})
	message, err := token.SigningString()
	if err != nil {
		return "", invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	signature, err := s.sign(ctx, message)
	if err != nil {
		return "", invalid
	}
	s.cached = message + "." + base64.RawURLEncoding.EncodeToString(signature)
	s.expires = expiry
	return s.cached, nil
}

type ServerKeys []*rsa.PublicKey

// Accept only deployment-pinned SPKI keys. Allow a second pin during rotation.
func ParseServerKeys(pins string) (ServerKeys, error) {
	var keys ServerKeys
	for _, pin := range strings.Split(pins, ",") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pin))
		if err != nil || len(keys) >= 2 {
			return nil, invalid
		}
		parsed, err := x509.ParsePKIXPublicKey(raw)
		key, ok := parsed.(*rsa.PublicKey)
		if err != nil || !ok || key.N.BitLen() < 2048 {
			return nil, invalid
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (keys ServerKeys) Accept(header string) bool {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || len(raw) > 4096 {
		return false
	}
	for _, key := range keys {
		claims := new(jwt.RegisteredClaims)
		token, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return key, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("authrail-server"), jwt.WithAudience("authrail-gateway"),
			jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
		if err == nil && token.Valid && token.Header["typ"] == "JWT" && len(claims.Audience) == 1 && claims.IssuedAt != nil && claims.ExpiresAt != nil &&
			claims.ExpiresAt.After(claims.IssuedAt.Time) && claims.ExpiresAt.Sub(claims.IssuedAt.Time) <= lifetime {
			return true
		}
	}
	return false
}
