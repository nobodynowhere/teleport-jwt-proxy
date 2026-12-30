package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/golang-jwt/jwt/v5"
)

const maxJWTBytes = 64 << 10
const maxIdentityHeaderBytes = 16 << 10

var errInvalidAssertion = errors.New("invalid assertion")
var errMapping = errors.New("invalid identity claims")

type authenticator struct {
	keys     *keyCache
	cfg      JWTConfig
	mappings []Mapping
	parser   *jwt.Parser
}

func newAuthenticator(keys *keyCache, c *Config) *authenticator {
	j := c.Authentication.JWT
	return &authenticator{keys: keys, cfg: j, mappings: c.Headers.Mappings,
		parser: jwt.NewParser(jwt.WithValidMethods(j.AllowedAlgorithms), jwt.WithIssuer(j.Issuer), jwt.WithAudience(j.Audiences...),
			jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(j.ClockSkew), jwt.WithStrictDecoding())}
}

// Reject duplicate top-level claim names before parsing; different consumers
// must not disagree about which issuer, audience, or identity was signed.
func uniqueObject(segment string) error {
	b, e := base64.RawURLEncoding.Strict().DecodeString(segment)
	if e != nil {
		return e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return errInvalidAssertion
	}
	seen := map[string]bool{}
	for d.More() {
		t, e = d.Token()
		if e != nil {
			return e
		}
		k, ok := t.(string)
		if !ok || seen[k] {
			return errInvalidAssertion
		}
		seen[k] = true
		var v json.RawMessage
		if e = d.Decode(&v); e != nil {
			return e
		}
	}
	if t, e = d.Token(); e != nil || t != json.Delim('}') {
		return errInvalidAssertion
	}
	if _, e = d.Token(); e != io.EOF {
		return errInvalidAssertion
	}
	return nil
}
func (a *authenticator) verify(ctx context.Context, h http.Header) (jwt.MapClaims, error) {
	values := h.Values(a.cfg.Header)
	if len(values) != 1 || len(values[0]) == 0 || len(values[0]) > maxJWTBytes {
		return nil, errInvalidAssertion
	}
	raw := values[0]
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || uniqueObject(parts[0]) != nil || uniqueObject(parts[1]) != nil {
		return nil, errInvalidAssertion
	}
	keyfunc := func(t *jwt.Token) (any, error) {
		alg := t.Method.Alg()
		if !slices.Contains(a.cfg.AllowedAlgorithms, alg) {
			return nil, errInvalidAssertion
		}
		// Unsupported JOSE critical headers and externally supplied key sources
		// must never influence the pinned JWKS trust root.
		for _, k := range []string{"crit", "jku", "jwk", "x5u", "x5c"} {
			if _, ok := t.Header[k]; ok {
				return nil, errInvalidAssertion
			}
		}
		var kid string
		if x, ok := t.Header["kid"]; ok {
			kid, ok = x.(string)
			if !ok || kid == "" || len(kid) > 256 {
				return nil, errInvalidAssertion
			}
		}
		return a.keys.get(ctx, alg, kid)
	}
	parse := func() (jwt.MapClaims, *jwt.Token, error) {
		claims := jwt.MapClaims{}
		t, e := a.parser.ParseWithClaims(raw, claims, keyfunc)
		return claims, t, e
	}
	claims, t, e := parse()
	// Teleport may issue assertions without a kid. A signing rotation can
	// then be detected only by signature failure, so allow a throttled retry.
	if errors.Is(e, jwt.ErrTokenSignatureInvalid) && t != nil && t.Header["kid"] == nil {
		if a.keys.refresh(ctx, true) == nil {
			claims, t, e = parse()
		}
	}
	if e != nil || t == nil || !t.Valid {
		if errors.Is(e, errKeysUnavailable) || !a.keys.ready() {
			return nil, errKeysUnavailable
		}
		return nil, errInvalidAssertion
	}
	s, ok := claims["sub"].(string)
	if !ok || !validIdentityValue(s) {
		return nil, errInvalidAssertion
	}
	return claims, nil
}
func validIdentityValue(s string) bool {
	if s == "" || len(s) > 4096 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}
func identityHeaders(claims jwt.MapClaims, mappings []Mapping) (http.Header, error) {
	h := make(http.Header)
	total := 0
	for _, m := range mappings {
		v, ok := claims[m.Claim]
		if !ok || v == nil {
			if m.Required {
				return nil, fmt.Errorf("%w: missing required claim", errMapping)
			}
			continue
		}
		var src []string
		switch x := v.(type) {
		case string:
			src = []string{x}
		case []any:
			if m.Separator == "" {
				return nil, errMapping
			}
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, errMapping
				}
				src = append(src, s)
			}
		case []string:
			if m.Separator == "" {
				return nil, errMapping
			}
			src = x
		default:
			return nil, errMapping
		}
		out := make([]string, 0, len(src))
		for _, s := range src {
			if !validIdentityValue(s) || m.Separator != "" && strings.Contains(s, m.Separator) {
				return nil, errMapping
			}
			if len(m.AllowedValues) > 0 && !slices.Contains(m.AllowedValues, s) {
				continue
			}
			if v, ok := m.Rename[s]; ok {
				s = v
			}
			if !validIdentityValue(s) || m.Separator != "" && strings.Contains(s, m.Separator) {
				return nil, errMapping
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			if m.Required {
				return nil, errMapping
			}
			continue
		}
		value := strings.Join(out, m.Separator)
		total += len(m.Name) + len(value)
		if total > maxIdentityHeaderBytes {
			return nil, errMapping
		}
		h.Set(m.Name, value)
	}
	return h, nil
}
