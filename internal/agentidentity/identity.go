package agentidentity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Identity struct {
	privateKey ed25519.PrivateKey
	publicKey  ed25519.PublicKey
}

func LoadOrCreate(path string) (*Identity, error) {
	if path == "" {
		return nil, errors.New("agent identity file is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create identity directory: %w", err)
	}
	seed, err := os.ReadFile(path)
	if err == nil {
		decoded, decodeErr := base64.RawStdEncoding.DecodeString(string(seed))
		if decodeErr != nil {
			decoded, decodeErr = base64.StdEncoding.DecodeString(string(seed))
		}
		if decodeErr == nil && len(decoded) == ed25519.SeedSize {
			privateKey := ed25519.NewKeyFromSeed(decoded)
			return &Identity{privateKey: privateKey, publicKey: privateKey.Public().(ed25519.PublicKey)}, nil
		}
		return nil, errors.New("agent identity file is invalid")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read agent identity: %w", err)
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate agent identity: %w", err)
	}
	seed = privateKey.Seed()
	encoded := []byte(base64.RawStdEncoding.EncodeToString(seed))
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		return nil, fmt.Errorf("write agent identity: %w", err)
	}
	return &Identity{privateKey: privateKey, publicKey: privateKey.Public().(ed25519.PublicKey)}, nil
}

func (identity *Identity) PublicKeyBase64() string {
	return base64.RawStdEncoding.EncodeToString(identity.publicKey)
}

func (identity *Identity) Sign(message []byte) (string, error) {
	if len(identity.privateKey) != ed25519.PrivateKeySize {
		return "", errors.New("agent identity is not initialized")
	}
	signature := ed25519.Sign(identity.privateKey, message)
	return base64.RawURLEncoding.EncodeToString(signature), nil
}
