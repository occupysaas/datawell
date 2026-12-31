// Package catalog connects DataWell to Unity Catalog: it signs identity tokens
// for people, answers the catalog's permission questions, and serves the
// compatible catalog API in front of it.
package catalog

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/occupysaas/datawell/internal/httpapi"
)

// Key is an RSA signing key for catalog identity tokens.
type Key struct {
	ID      string
	Private *rsa.PrivateKey
}

// KeySet holds the active signing key (Keys[0]) and any extra public keys
// published alongside it during rotation.
type KeySet struct {
	Keys []Key
}

// GenerateKey makes a fresh 2048-bit RSA signing key (for tests).
func GenerateKey() (Key, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return Key{}, err
	}
	id, err := keyID(&priv.PublicKey)
	if err != nil {
		return Key{}, err
	}
	return Key{ID: id, Private: priv}, nil
}

// NewKeySet builds a KeySet from one or more RSA private keys.
func NewKeySet(keys ...Key) (*KeySet, error) {
	if len(keys) == 0 {
		return nil, errors.New("at least one catalog signing key is required")
	}
	out := make([]Key, len(keys))
	for i, k := range keys {
		if k.Private == nil {
			return nil, errors.New("catalog signing key is nil")
		}
		if k.Private.N.BitLen() < 2048 {
			return nil, errors.New("catalog signing key must be at least 2048 bits")
		}
		id := k.ID
		if id == "" {
			var err error
			id, err = keyID(&k.Private.PublicKey)
			if err != nil {
				return nil, err
			}
		}
		out[i] = Key{ID: id, Private: k.Private}
	}
	return &KeySet{Keys: out}, nil
}

// LoadKeyFiles reads one or more PEM-encoded RSA private key files. The first
// file is used for signing; all files are published in the JWKS for key rotation.
func LoadKeyFiles(paths ...string) (*KeySet, error) {
	var keys []Key
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read catalog signing key %s: %w", p, err)
		}
		priv, err := parseRSAPrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("parse catalog signing key %s: %w", p, err)
		}
		id, err := keyID(&priv.PublicKey)
		if err != nil {
			return nil, err
		}
		keys = append(keys, Key{ID: id, Private: priv})
	}
	return NewKeySet(keys...)
}

func parseRSAPrivateKey(raw []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("key is not RSA")
		}
		return rsaKey, nil
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New("unsupported private key format; expected PKCS#8 or PKCS#1 RSA PEM")
}

// keyID derives a stable kid from the RSA public key itself.
func keyID(pub *rsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:16]), nil
}

// SignIDToken creates a 5-minute RS256 identity token for Unity Catalog's token
// exchange endpoint.
func (ks *KeySet) SignIDToken(issuer, audience, email string, now time.Time) (string, error) {
	if ks == nil || len(ks.Keys) == 0 {
		return "", errors.New("no catalog signing key loaded")
	}
	active := ks.Keys[0]
	headerJSON, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": active.ID,
	})
	if err != nil {
		return "", err
	}
	iat := now.Unix()
	claimsJSON, err := json.Marshal(map[string]any{
		"iss":   issuer,
		"aud":   audience,
		"sub":   email,
		"email": email,
		"iat":   iat,
		"exp":   iat + 300,
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString
	signingInput := enc(headerJSON) + "." + enc(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, active.Private, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + enc(sig), nil
}

type jwkPublic struct {
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// PublicJWKS returns only the public half of every key in ks.
func (ks *KeySet) PublicJWKS() map[string]any {
	keys := make([]jwkPublic, 0, len(ks.Keys))
	for _, k := range ks.Keys {
		pub := &k.Private.PublicKey
		keys = append(keys, jwkPublic{
			Kty: "RSA",
			Alg: "RS256",
			Use: "sig",
			Kid: k.ID,
			N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		})
	}
	return map[string]any{"keys": keys}
}

// DiscoveryRoutes publishes the OpenID discovery document and public JWKS.
// Must be registered before the catch-all /.well-known/ 404 handler.
func (ks *KeySet) DiscoveryRoutes(mux *http.ServeMux, issuer string) {
	if ks == nil || len(ks.Keys) == 0 || issuer == "" {
		return
	}
	issuer = strings.TrimSuffix(issuer, "/")
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		httpapi.JSON(w, http.StatusOK, map[string]string{
			"issuer":   issuer,
			"jwks_uri": issuer + "/.well-known/jwks.json",
		})
	})
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		httpapi.JSON(w, http.StatusOK, ks.PublicJWKS())
	})
}
