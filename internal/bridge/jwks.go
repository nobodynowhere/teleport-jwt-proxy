package bridge

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const maxJWKSBytes = 512 << 10
const maxKeys = 64

var errKeysUnavailable = errors.New("signing keys unavailable")
var errUnknownKID = errors.New("unknown signing key")

type jwk struct {
	Kty    string   `json:"kty"`
	Kid    string   `json:"kid"`
	Alg    string   `json:"alg"`
	Use    string   `json:"use"`
	KeyOps []string `json:"key_ops"`
	N      string   `json:"n"`
	E      string   `json:"e"`
	Crv    string   `json:"crv"`
	X      string   `json:"x"`
	Y      string   `json:"y"`
}
type verificationKey struct {
	id  string
	alg string
	key crypto.PublicKey
}
type keyCache struct {
	cfg         JWTConfig
	client      *http.Client
	log         *slog.Logger
	metrics     *metrics
	mu          sync.RWMutex
	keys        []verificationKey
	fetched     time.Time
	refreshMu   sync.Mutex
	lastAttempt time.Time
}

func transportWithCA(caFile string) (*http.Transport, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	t.ResponseHeaderTimeout = 10 * time.Second
	if caFile != "" {
		b, e := os.ReadFile(caFile)
		if e != nil {
			return nil, e
		}
		pool, e := x509.SystemCertPool()
		if e != nil {
			return nil, e
		}
		if !pool.AppendCertsFromPEM(b) {
			return nil, errors.New("no valid CA certificates in file")
		}
		t.TLSClientConfig.RootCAs = pool
	}
	return t, nil
}
func newKeyCache(cfg JWTConfig, m *metrics, log *slog.Logger) (*keyCache, error) {
	t, e := transportWithCA(cfg.CAFile)
	if e != nil {
		return nil, e
	}
	return &keyCache{cfg: cfg, metrics: m, log: log, client: &http.Client{Transport: t, Timeout: cfg.FetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("JWKS redirects disabled") }}}, nil
}
func decodeNum(s string) (*big.Int, error) {
	b, e := base64.RawURLEncoding.DecodeString(s)
	if e != nil || len(b) == 0 {
		return nil, errors.New("invalid JWK numeric field")
	}
	return new(big.Int).SetBytes(b), nil
}
func convertKey(j jwk, allowed []string) (verificationKey, bool, error) {
	if j.Use != "" && j.Use != "sig" || len(j.KeyOps) > 0 && !slices.Contains(j.KeyOps, "verify") {
		return verificationKey{}, false, nil
	}
	var k verificationKey
	k.id = j.Kid
	switch j.Kty {
	case "RSA":
		k.alg = "RS256"
		if !slices.Contains(allowed, k.alg) || j.Alg != "" && j.Alg != k.alg {
			return k, false, nil
		}
		n, e := decodeNum(j.N)
		if e != nil || n.BitLen() < 2048 || n.BitLen() > 8192 || n.Bit(0) == 0 {
			return k, false, errors.New("invalid RSA modulus")
		}
		exp, e := decodeNum(j.E)
		if e != nil || !exp.IsInt64() || exp.Int64() < 3 || exp.Int64() > 2147483647 || exp.Bit(0) == 0 {
			return k, false, errors.New("invalid RSA exponent")
		}
		k.key = &rsa.PublicKey{N: n, E: int(exp.Int64())}
	case "EC":
		k.alg = "ES256"
		if !slices.Contains(allowed, k.alg) || j.Alg != "" && j.Alg != k.alg || j.Crv != "P-256" {
			return k, false, nil
		}
		x, e := decodeNum(j.X)
		if e != nil {
			return k, false, e
		}
		y, e := decodeNum(j.Y)
		if e != nil {
			return k, false, e
		}
		curve := elliptic.P256()
		if !curve.IsOnCurve(x, y) {
			return k, false, errors.New("invalid elliptic curve point")
		}
		k.key = &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
	default:
		return k, false, nil
	}
	return k, true, nil
}
func (c *keyCache) refresh(ctx context.Context, onDemand bool) error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if onDemand && time.Since(c.lastAttempt) < c.cfg.UnknownKIDRefreshInterval {
		return errUnknownKID
	}
	c.lastAttempt = time.Now()
	c.metrics.jwksRefresh.Inc()
	if e := c.fetch(ctx); e != nil {
		c.metrics.jwksErrors.Inc()
		c.log.Warn("JWKS refresh failed", "reason", "fetch_or_validation_error")
		return e
	}
	return nil
}
func (c *keyCache) fetch(ctx context.Context) error {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.JWKSURL, nil)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "application/json")
	res, e := c.client.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("JWKS response status %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, maxJWKSBytes+1))
	if e != nil {
		return e
	}
	if len(b) > maxJWKSBytes {
		return errors.New("JWKS too large")
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if e = json.Unmarshal(b, &doc); e != nil {
		return e
	}
	if len(doc.Keys) == 0 || len(doc.Keys) > maxKeys {
		return errors.New("invalid JWKS key count")
	}
	ks := make([]verificationKey, 0, len(doc.Keys))
	seen := map[string]bool{}
	for _, j := range doc.Keys {
		k, ok, e := convertKey(j, c.cfg.AllowedAlgorithms)
		if e != nil {
			return e
		}
		if !ok {
			continue
		}
		if k.id != "" {
			id := k.alg + "\x00" + k.id
			if seen[id] {
				return errors.New("duplicate JWK key ID")
			}
			seen[id] = true
		}
		ks = append(ks, k)
	}
	if len(ks) == 0 {
		return errors.New("no usable signing keys")
	}
	now := time.Now()
	c.mu.Lock()
	c.keys = ks
	c.fetched = now
	c.mu.Unlock()
	c.metrics.jwksLast.Set(float64(now.Unix()))
	c.log.Info("JWKS updated", "key_count", len(ks))
	return nil
}
func (c *keyCache) ready() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.keys) > 0 && time.Since(c.fetched) <= c.cfg.MaxKeyAge
}
func (c *keyCache) lookup(alg, kid string) (jwt.VerificationKeySet, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var set jwt.VerificationKeySet
	if len(c.keys) == 0 || time.Since(c.fetched) > c.cfg.MaxKeyAge {
		return set, errKeysUnavailable
	}
	for _, k := range c.keys {
		if k.alg == alg && (kid == "" || k.id == kid) {
			set.Keys = append(set.Keys, k.key)
		}
	}
	if len(set.Keys) == 0 {
		return set, errUnknownKID
	}
	return set, nil
}
func (c *keyCache) get(ctx context.Context, alg, kid string) (jwt.VerificationKeySet, error) {
	set, e := c.lookup(alg, kid)
	if e == nil {
		return set, nil
	}
	// Bounded retry on unknown key or stale cache; never fall back to unrelated kid.
	_ = c.refresh(ctx, true)
	return c.lookup(alg, kid)
}
func (c *keyCache) run(ctx context.Context) {
	t := time.NewTicker(c.cfg.RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = c.refresh(ctx, false)
		}
	}
}
