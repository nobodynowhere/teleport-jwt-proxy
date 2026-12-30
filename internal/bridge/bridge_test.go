package bridge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testConfig(t *testing.T, upstream, jwks, ca string) Config {
	t.Helper()
	c := defaults()
	c.Version = 1
	c.PublicIssuer = "https://dex.example.test"
	c.Upstream.URL = upstream
	c.Listeners.Application = Listener{Address: "127.0.0.1:8443", TLS: TLSFiles{CertFile: "cert.pem", KeyFile: "key.pem"}}
	c.Listeners.Backchannel = Backchannel{Listener: Listener{Address: "127.0.0.1:8444", TLS: TLSFiles{CertFile: "cert.pem", KeyFile: "key.pem"}, AllowedCIDRs: []string{"127.0.0.1/32"}}}
	j := &c.Authentication.JWT
	j.Issuer = "teleport.example.test"
	j.Audiences = []string{"https://origin.example.test:8443"}
	j.JWKSURL = jwks
	j.CAFile = ca
	c.Headers.InjectPaths = []string{"/callback/teleport"}
	c.Headers.Mappings = []Mapping{{Name: "X-Remote-User", Claim: "username", Required: true}, {Name: "X-Remote-User-Id", Claim: "sub", Required: true}, {Name: "X-Remote-Group", Claim: "roles", Required: true, Separator: ","}}
	return c
}
func rsaJWK(k *rsa.PrivateKey, kid string) jwk {
	enc := base64.RawURLEncoding.EncodeToString
	return jwk{Kty: "RSA", Kid: kid, Use: "sig", Alg: "RS256", N: enc(k.N.Bytes()), E: enc(big.NewInt(int64(k.E)).Bytes())}
}
func claims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": "teleport.example.test", "aud": []string{"https://origin.example.test:8443"}, "sub": "alice", "username": "alice", "roles": []string{"reader", "operator"}, "iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(time.Minute).Unix()}
}
func signed(t *testing.T, m jwt.SigningMethod, key any, kid string, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(m, c)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, e := tok.SignedString(key)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

type fixture struct {
	b            *Bridge
	key          *rsa.PrivateKey
	c            Config
	mu           sync.Mutex
	keys         []jwk
	down         bool
	hits         int
	upstreamHits int
	lastHeader   http.Header
	lastURI      string
	lastHost     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{}
	var e error
	f.key, e = rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	f.keys = []jwk{rsaJWK(f.key, "current")}
	j := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		if f.down {
			w.WriteHeader(503)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": f.keys})
	}))
	t.Cleanup(j.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	cert := j.Certificate()
	pem := "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(cert.Raw) + "\n-----END CERTIFICATE-----\n"
	if e = os.WriteFile(ca, []byte(pem), 0600); e != nil {
		t.Fatal(e)
	}
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.upstreamHits++
		f.lastHeader = r.Header.Clone()
		f.lastURI = r.URL.RequestURI()
		f.lastHost = r.Host
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("upstream"))
	}))
	t.Cleanup(u.Close)
	f.c = testConfig(t, u.URL, j.URL, ca)
	f.b, e = New(f.c, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.b.Close)
	if e = f.b.Refresh(context.Background()); e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) request(t *testing.T, listener, method, url, token string, h http.Header, peer string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, nil)
	if h != nil {
		req.Header = h.Clone()
	}
	if token != "" {
		req.Header.Set(f.c.Authentication.JWT.Header, token)
	}
	req.RemoteAddr = peer
	w := httptest.NewRecorder()
	handler := f.b.ApplicationHandler()
	if listener == "backchannel" {
		handler = f.b.BackchannelHandler()
	}
	handler.ServeHTTP(w, req)
	return w
}
func TestApplicationJWTAndHeaderSanitization(t *testing.T) {
	f := newFixture(t)
	raw := signed(t, jwt.SigningMethodRS256, f.key, "current", claims())
	h := http.Header{"X-Remote-User": []string{"mallory"}, "X-Remote-Group": []string{"admin"}, "X-Remote-User-Email": []string{"mallory@example.test"}, "X-Forwarded-For": []string{"127.0.0.1"}, "Authorization": []string{"Bearer untrusted"}, "Connection": []string{"X-Remote-Group"}}
	w := f.request(t, "application", "GET", "/callback/teleport?state=a%2Bb", raw, h, "10.0.0.1:12345")
	if w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if f.lastHeader.Get("X-Remote-User") != "alice" || f.lastHeader.Get("X-Remote-Group") != "reader,operator" || f.lastHeader.Get("X-Remote-User-Id") != "alice" {
		t.Fatalf("mapping failed: %v", f.lastHeader)
	}
	for _, k := range []string{"X-Remote-User-Email", "Authorization", "Teleport-Jwt-Assertion", "X-Forwarded-For"} {
		if f.lastHeader.Get(k) != "" {
			t.Errorf("unexpected forwarded %s", k)
		}
	}
	if f.lastURI != "/callback/teleport?state=a%2Bb" || f.lastHost != "dex.example.test" {
		t.Fatalf("routing state/host mismatch: %s %s", f.lastURI, f.lastHost)
	}
	for _, p := range []string{"/token", "/token/", "/userinfo"} {
		if w = f.request(t, "application", "POST", p, raw, h, "10.0.0.1:12345"); w.Code != 404 {
			t.Fatalf("browser machine endpoint %s: %d", p, w.Code)
		}
	}
	w = f.request(t, "application", "GET", "/auth", raw, h, "10.0.0.1:12345")
	if w.Code != 200 || f.lastHeader.Get("X-Remote-User") != "" {
		t.Fatal("identity headers injected outside callback")
	}
}
func TestRejectedAssertions(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name   string
		mutate func(jwt.MapClaims)
	}{
		{"wrong issuer", func(c jwt.MapClaims) { c["iss"] = "other" }},
		{"wrong audience", func(c jwt.MapClaims) { c["aud"] = []string{"other"} }},
		{"missing audience", func(c jwt.MapClaims) { delete(c, "aud") }},
		{"expiry", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }},
		{"missing expiry", func(c jwt.MapClaims) { delete(c, "exp") }},
		{"future nbf", func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Hour).Unix() }},
		{"future iat", func(c jwt.MapClaims) { c["iat"] = time.Now().Add(time.Hour).Unix() }},
		{"missing subject", func(c jwt.MapClaims) { delete(c, "sub") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := claims()
			tc.mutate(c)
			w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodRS256, f.key, "current", c), nil, "10.0.0.1:1")
			if w.Code != 401 {
				t.Fatalf("got %d", w.Code)
			}
		})
	}
	badKey, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{"", "invalid", signed(t, jwt.SigningMethodHS256, []byte("secret"), "current", claims()), signed(t, jwt.SigningMethodRS256, badKey, "current", claims()), signed(t, jwt.SigningMethodRS256, f.key, "unknown", claims())} {
		w := f.request(t, "application", "GET", "/callback/teleport", raw, http.Header{"X-Remote-User": []string{"alice"}}, "10.0.0.1:1")
		if w.Code != 401 {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	}
	raw := signed(t, jwt.SigningMethodRS256, f.key, "current", claims())
	w := f.request(t, "application", "GET", "/callback/teleport", "", http.Header{"Teleport-Jwt-Assertion": []string{raw, raw}}, "10.0.0.1:1")
	if w.Code != 401 {
		t.Fatal("accepted duplicate assertion")
	}
	if f.upstreamHits != 0 {
		t.Fatal("invalid identity forwarded")
	}
}
func TestClaimValidation(t *testing.T) {
	f := newFixture(t)
	for _, value := range []any{[]string{"admin,operator"}, []any{"reader", 7}, []string{"reader\r\nX-Remote-User: admin"}, []string{}, 42} {
		c := claims()
		c["roles"] = value
		w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodRS256, f.key, "current", c), nil, "10.0.0.1:1")
		if w.Code != 403 {
			t.Fatalf("malformed role accepted: %v status %d", value, w.Code)
		}
	}
	c := claims()
	delete(c, "username")
	w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodRS256, f.key, "current", c), nil, "10.0.0.1:1")
	if w.Code != 403 {
		t.Fatal("missing username accepted")
	}
	if f.upstreamHits != 0 {
		t.Fatal("invalid mappings forwarded")
	}
	h, e := identityHeaders(claims(), []Mapping{{Name: "X-Remote-Group", Claim: "roles", Separator: ",", AllowedValues: []string{"operator"}, Rename: map[string]string{"operator": "bao-operator"}}})
	if e != nil || h.Get("X-Remote-Group") != "bao-operator" {
		t.Fatal("role filter/rename failed")
	}
}
func TestBackchannelIsolation(t *testing.T) {
	f := newFixture(t)
	h := http.Header{"Authorization": []string{"Basic client-credentials"}, "X-Remote-User": []string{"spoof"}, "X-Remote-Group": []string{"admin"}, "X-Forwarded-For": []string{"127.0.0.1"}}
	for _, tc := range []struct {
		path, method, peer string
		status             int
	}{
		{"/.well-known/openid-configuration", "GET", "127.0.0.1:1", 200},
		{"/keys", "GET", "127.0.0.1:1", 200},
		{"/token", "POST", "127.0.0.1:1", 200},
		{"/token", "GET", "127.0.0.1:1", 404},
		{"/auth", "GET", "127.0.0.1:1", 404},
		{"/callback/teleport", "GET", "127.0.0.1:1", 404},
		{"/userinfo", "GET", "127.0.0.1:1", 404},
		{"/token/../callback/teleport", "GET", "127.0.0.1:1", 400},
		{"/%74oken", "POST", "127.0.0.1:1", 400},
		{"/token%2f..%2fcallback%2fteleport", "POST", "127.0.0.1:1", 400},
		{"//token", "POST", "127.0.0.1:1", 400},
		{"/token", "POST", "10.0.0.1:1", 403},
	} {
		t.Run(tc.path+tc.method+tc.peer, func(t *testing.T) {
			w := f.request(t, "backchannel", tc.method, tc.path, "", h, tc.peer)
			if w.Code != tc.status {
				t.Fatalf("got %d want %d", w.Code, tc.status)
			}
			if w.Code == 200 && (f.lastHeader.Get("Authorization") != "Basic client-credentials" || f.lastHeader.Get("X-Remote-User") != "") {
				t.Fatal("OAuth credential lost or spoofed identity passed")
			}
		})
	}
	if f.upstreamHits != 3 {
		t.Fatalf("unexpected upstream requests: %d", f.upstreamHits)
	}
}
func TestJWKSRotationStaleAndNoKid(t *testing.T) {
	f := newFixture(t)
	noKid := signed(t, jwt.SigningMethodRS256, f.key, "", claims())
	if w := f.request(t, "application", "GET", "/callback/teleport", noKid, nil, "10.0.0.1:1"); w.Code != 200 {
		t.Fatalf("no kid got %d", w.Code)
	}
	newKey, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	f.mu.Lock()
	f.keys = []jwk{rsaJWK(newKey, "rotated")}
	f.mu.Unlock()
	// Allow an on-demand refresh without a wall clock delay.
	f.b.keys.refreshMu.Lock()
	f.b.keys.lastAttempt = time.Now().Add(-time.Minute)
	f.b.keys.refreshMu.Unlock()
	if w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodRS256, newKey, "rotated", claims()), nil, "10.0.0.1:1"); w.Code != 200 {
		t.Fatalf("key rotation got %d", w.Code)
	}
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	if e = f.b.Refresh(context.Background()); e == nil {
		t.Fatal("unavailable JWKS did not fail")
	}
	if !f.b.keys.ready() {
		t.Fatal("valid cache discarded on temporary outage")
	}
	f.b.keys.mu.Lock()
	f.b.keys.fetched = time.Now().Add(-time.Hour)
	f.b.keys.mu.Unlock()
	if w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodRS256, newKey, "rotated", claims()), nil, "10.0.0.1:1"); w.Code != 503 {
		t.Fatalf("stale key accepted: %d", w.Code)
	}
}
func TestES256AndUnknownKid(t *testing.T) {
	f := newFixture(t)
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	enc := base64.RawURLEncoding.EncodeToString
	f.mu.Lock()
	f.keys = []jwk{{Kty: "EC", Crv: "P-256", Kid: "ec", Alg: "ES256", Use: "sig", X: enc(k.X.FillBytes(make([]byte, 32))), Y: enc(k.Y.FillBytes(make([]byte, 32)))}}
	f.mu.Unlock()
	f.c.Authentication.JWT.AllowedAlgorithms = []string{"ES256"}
	b, e := New(f.c, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	if e = b.Refresh(context.Background()); e != nil {
		t.Fatal(e)
	}
	f.b = b
	if w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodES256, k, "ec", claims()), nil, "10.0.0.1:1"); w.Code != 200 {
		t.Fatalf("ES256 got %d", w.Code)
	}
	if w := f.request(t, "application", "GET", "/callback/teleport", signed(t, jwt.SigningMethodES256, k, "other", claims()), nil, "10.0.0.1:1"); w.Code != 401 {
		t.Fatal("fallback to unmatched kid")
	}
}
func TestConfigAndDuplicateClaims(t *testing.T) {
	f := newFixture(t)
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Upstream.URL = "http://10.0.0.1:5556" },
		func(c *Config) { c.Authentication.JWT.JWKSURL = "http://issuer.test/keys" },
		func(c *Config) { c.Listeners.Backchannel.AllowedCIDRs = []string{"0.0.0.0/0"} },
		func(c *Config) { c.Headers.Mappings[0].Name = "Authorization" },
		func(c *Config) { c.Headers.InjectPaths = []string{"/token"} },
		func(c *Config) { c.Authentication.JWT.AllowedAlgorithms = []string{"HS256"} },
	} {
		c := f.c
		c.Headers.Mappings = append([]Mapping(nil), f.c.Headers.Mappings...)
		mutate(&c)
		if c.Validate() == nil {
			t.Fatal("invalid config accepted")
		}
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"alice","sub":"mallory"}`))
	if uniqueObject(encoded) == nil {
		t.Fatal("duplicate JSON claim accepted")
	}
	// Unknown fields must not silently change behavior.
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte("version: 1\nunknown_field: true\n"), 0600)
	if _, e := LoadConfig(p); e == nil || !strings.Contains(e.Error(), "unknown_field") {
		t.Fatalf("expected strict YAML: %v", e)
	}
}
func TestMonitoring(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"/healthz", "/readyz", "/metrics"} {
		w := httptest.NewRecorder()
		f.b.MonitoringHandler().ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 200 {
			t.Fatalf("%s got %d", p, w.Code)
		}
		if p == "/metrics" && !strings.Contains(w.Body.String(), "jwt_proxy_build_info") {
			t.Fatal(fmt.Sprintf("metrics missing: %s", w.Body))
		}
	}
}

func TestApplicationPeerRestriction(t *testing.T) {
	f := newFixture(t)
	f.b.appCIDRs = []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}
	raw := signed(t, jwt.SigningMethodRS256, f.key, "current", claims())
	h := http.Header{"X-Forwarded-For": []string{"10.0.0.2"}}
	if w := f.request(t, "application", "GET", "/callback/teleport", raw, h, "10.0.0.1:12345"); w.Code != 403 {
		t.Fatalf("spoofed origin IP accepted: %d", w.Code)
	}
	if w := f.request(t, "application", "GET", "/callback/teleport", raw, nil, "10.0.0.2:12345"); w.Code != 200 {
		t.Fatalf("allowed peer rejected: %d", w.Code)
	}
}

func TestExampleConfig(t *testing.T) {
	c, err := LoadConfig("../../examples/proxy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Listeners.Application.AllowedCIDRs) != 1 || len(c.Listeners.Backchannel.AllowedCIDRs) != 1 || c.Authentication.JWT.Header != "Teleport-Jwt-Assertion" {
		t.Fatal("example ACL or JWT settings were not loaded")
	}
}
