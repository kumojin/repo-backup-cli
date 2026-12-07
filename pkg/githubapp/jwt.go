package githubapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const keySigningTimeout = 30 * time.Second

type KeySigner interface {
	SignSHA256Digest(ctx context.Context, digest []byte) ([]byte, error)
}

type JWTSigner struct {
	runCtx    context.Context
	keySigner KeySigner
}

func NewJWTSigner(runCtx context.Context, keySigner KeySigner) *JWTSigner {
	return &JWTSigner{runCtx: runCtx, keySigner: keySigner}
}

func (s *JWTSigner) Sign(claims jwt.Claims) (string, error) {
	signingInput, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SigningString()
	if err != nil {
		return "", fmt.Errorf("failed to build GitHub App JWT: %w", err)
	}

	digest := sha256.Sum256([]byte(signingInput))

	signCtx, cancel := context.WithTimeout(s.runCtx, keySigningTimeout)
	defer cancel()

	signature, err := s.keySigner.SignSHA256Digest(signCtx, digest[:])
	if err != nil {
		return "", fmt.Errorf("failed to sign GitHub App JWT: %w", err)
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}
