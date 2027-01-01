// Package serviceauth authenticates private service calls independently of user grants.
package serviceauth

import (
	"context"
	"encoding/base64"
	"errors"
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
