package githubapp

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type localRSAKeySigner struct {
	key *rsa.PrivateKey
}

func (s localRSAKeySigner) SignSHA256Digest(_ context.Context, digest []byte) ([]byte, error) {
	return rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest)
}

type deadlineRecordingKeySigner struct {
	hadDeadline bool
}

func (s *deadlineRecordingKeySigner) SignSHA256Digest(ctx context.Context, _ []byte) ([]byte, error) {
	_, s.hadDeadline = ctx.Deadline()
	return []byte("signature"), nil
}

type failingKeySigner struct{}

func (failingKeySigner) SignSHA256Digest(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("key vault unavailable")
}

func TestJWTSignerProducesAnRS256TokenVerifiableWithTheAppPublicKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	issuedAt := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	claims := &jwt.RegisteredClaims{
		Issuer:    "123456",
		IssuedAt:  jwt.NewNumericDate(issuedAt),
		ExpiresAt: jwt.NewNumericDate(issuedAt.Add(2 * time.Minute)),
	}

	token, err := NewJWTSigner(context.Background(), localRSAKeySigner{key: key}).Sign(claims)
	require.NoError(t, err)

	parsed, err := jwt.ParseWithClaims(token, &jwt.RegisteredClaims{}, func(parsedToken *jwt.Token) (any, error) {
		assert.Equal(t, "RS256", parsedToken.Method.Alg())
		return &key.PublicKey, nil
	})
	require.NoError(t, err)
	assert.True(t, parsed.Valid)
	assert.Equal(t, "123456", parsed.Claims.(*jwt.RegisteredClaims).Issuer)
	assert.Equal(t, issuedAt.Unix(), parsed.Claims.(*jwt.RegisteredClaims).IssuedAt.Unix())
	assert.Equal(t, issuedAt.Add(2*time.Minute).Unix(), parsed.Claims.(*jwt.RegisteredClaims).ExpiresAt.Unix())
}

func TestJWTSignerFailsWhenTheKeyCannotSign(t *testing.T) {
	_, err := NewJWTSigner(context.Background(), failingKeySigner{}).Sign(&jwt.RegisteredClaims{Issuer: "123456"})

	assert.ErrorContains(t, err, "key vault unavailable")
}

func TestJWTSignerBoundsEachKeySigningCallWithADeadline(t *testing.T) {
	keySigner := &deadlineRecordingKeySigner{}

	_, err := NewJWTSigner(context.Background(), keySigner).Sign(&jwt.RegisteredClaims{Issuer: "123456"})

	require.NoError(t, err)
	assert.True(t, keySigner.hadDeadline)
}
