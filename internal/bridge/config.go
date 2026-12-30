package bridge

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
)

type TLSFiles struct {
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}
type Listener struct {
	Address      string   `yaml:"address"`
	TLS          TLSFiles `yaml:"tls"`
	AllowedCIDRs []string `yaml:"allowed_cidrs"`
}
type Backchannel struct {
	Listener      `yaml:",inline"`
	AllowUserinfo bool `yaml:"allow_userinfo"`
}
type JWTConfig struct {
	Header                    string        `yaml:"header"`
	Issuer                    string        `yaml:"issuer"`
	Audiences                 []string      `yaml:"audiences"`
	JWKSURL                   string        `yaml:"jwks_url"`
	CAFile                    string        `yaml:"ca_file"`
	AllowedAlgorithms         []string      `yaml:"allowed_algorithms"`
	ClockSkew                 time.Duration `yaml:"clock_skew"`
	RefreshInterval           time.Duration `yaml:"refresh_interval"`
	MaxKeyAge                 time.Duration `yaml:"max_key_age"`
	FetchTimeout              time.Duration `yaml:"fetch_timeout"`
	UnknownKIDRefreshInterval time.Duration `yaml:"unknown_kid_refresh_interval"`
}
type Mapping struct {
	Name          string            `yaml:"name"`
	Claim         string            `yaml:"claim"`
	Required      bool              `yaml:"required"`
	Separator     string            `yaml:"separator"`
	AllowedValues []string          `yaml:"allowed_values"`
	Rename        map[string]string `yaml:"rename"`
}
type Config struct {
	Version      int    `yaml:"version"`
	PublicIssuer string `yaml:"public_issuer"`
	Upstream     struct {
		URL    string `yaml:"url"`
		CAFile string `yaml:"ca_file"`
	} `yaml:"upstream"`
	Listeners struct {
		Application Listener    `yaml:"application"`
		Backchannel Backchannel `yaml:"backchannel"`
	} `yaml:"listeners"`
	Authentication struct {
		JWT JWTConfig `yaml:"jwt"`
	} `yaml:"authentication"`
	Headers struct {
		Mappings    []Mapping `yaml:"mappings"`
		InjectPaths []string  `yaml:"inject_paths"`
	} `yaml:"headers"`
	Logging struct {
		Level  string `yaml:"level"`
		Format string `yaml:"format"`
	} `yaml:"logging"`
	Metrics struct {
		Enabled bool   `yaml:"enabled"`
		Address string `yaml:"address"`
	} `yaml:"metrics"`
}

func defaults() Config {
	var c Config
	c.Authentication.JWT = JWTConfig{Header: "Teleport-Jwt-Assertion", AllowedAlgorithms: []string{"RS256"},
		ClockSkew: 30 * time.Second, RefreshInterval: 5 * time.Minute, MaxKeyAge: 30 * time.Minute,
		FetchTimeout: 5 * time.Second, UnknownKIDRefreshInterval: 10 * time.Second}
	c.Logging.Level = "info"
	c.Logging.Format = "json"
	c.Metrics.Enabled = true
	c.Metrics.Address = "127.0.0.1:9091"
	return c
}
func LoadConfig(filename string) (Config, error) {
	c := defaults()
	f, err := os.Open(filename)
	if err != nil {
		return c, err
	}
	defer f.Close()
	const maxConfig = 1 << 20
	d := yaml.NewDecoder(io.LimitReader(f, maxConfig+1))
	d.KnownFields(true)
	if err = d.Decode(&c); err != nil {
		return c, fmt.Errorf("decode configuration: %w", err)
	}
	var extra any
	if err = d.Decode(&extra); err != io.EOF {
		return c, errors.New("configuration must contain exactly one YAML document")
	}
	return c, c.Validate()
}

func parseURL(raw string, httpsOnly, rootOnly bool) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && (httpsOnly || u.Scheme != "http")) {
		return nil, errors.New("invalid absolute HTTP(S) URL")
	}
	if rootOnly && u.Path != "" && u.Path != "/" {
		return nil, errors.New("only root URL is supported")
	}
	return u, nil
}
func loopbackHost(host string) bool {
	ip, e := netip.ParseAddr(host)
	return e == nil && ip.IsLoopback()
}
func listenerAddress(s string, loopbackOnly bool) error {
	h, p, e := net.SplitHostPort(s)
	if e != nil || p == "" {
		return errors.New("listener address must be host:port")
	}
	if loopbackOnly && !loopbackHost(h) {
		return errors.New("monitoring listener must bind a literal loopback address")
	}
	return nil
}
func cleanPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\%\x00") || strings.Contains(p, "//") {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	return p == "/" || path.Clean(p) == strings.TrimSuffix(p, "/")
}
func validHeaderName(s string) bool {
	if len(s) == 0 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}

func (c *Config) Validate() error {
	if c.Version != 1 {
		return errors.New("version must be 1")
	}
	if _, e := parseURL(c.PublicIssuer, true, true); e != nil {
		return fmt.Errorf("public_issuer: %w", e)
	}
	u, e := parseURL(c.Upstream.URL, false, true)
	if e != nil || !loopbackHost(u.Hostname()) || u.Port() == "" {
		return errors.New("upstream.url must be a root HTTP(S) URL with a literal loopback address")
	}
	for _, l := range []Listener{c.Listeners.Application, c.Listeners.Backchannel.Listener} {
		if e = listenerAddress(l.Address, false); e != nil {
			return e
		}
		if l.TLS.CertFile == "" || l.TLS.KeyFile == "" {
			return errors.New("each listener requires TLS certificate and private key files")
		}
	}
	if c.Listeners.Application.Address == c.Listeners.Backchannel.Address {
		return errors.New("application and backchannel addresses must differ")
	}
	if len(c.Listeners.Backchannel.AllowedCIDRs) == 0 {
		return errors.New("backchannel allowed_cidrs must not be empty")
	}
	for _, s := range append(slices.Clone(c.Listeners.Backchannel.AllowedCIDRs), c.Listeners.Application.AllowedCIDRs...) {
		p, e := netip.ParsePrefix(s)
		if e != nil || p.Bits() == 0 {
			return fmt.Errorf("invalid or unrestricted listener CIDR: %s", s)
		}
	}
	j := &c.Authentication.JWT
	if !validHeaderName(j.Header) || strings.EqualFold(j.Header, "Authorization") || strings.EqualFold(j.Header, "Cookie") || strings.HasPrefix(strings.ToLower(j.Header), "x-remote-") {
		return errors.New("jwt.header must be a dedicated assertion header")
	}
	if strings.TrimSpace(j.Issuer) == "" || len(j.Audiences) == 0 {
		return errors.New("jwt issuer and audiences required")
	}
	for _, a := range j.Audiences {
		if strings.TrimSpace(a) == "" {
			return errors.New("empty audience")
		}
	}
	if _, e = parseURL(j.JWKSURL, true, false); e != nil {
		return fmt.Errorf("jwks_url: %w", e)
	}
	if len(j.AllowedAlgorithms) == 0 {
		return errors.New("allowed_algorithms required")
	}
	for _, a := range j.AllowedAlgorithms {
		if a != "RS256" && a != "ES256" {
			return fmt.Errorf("unsupported algorithm %q (RS256 or ES256 only)", a)
		}
	}
	if j.ClockSkew < 0 || j.ClockSkew > 2*time.Minute || j.FetchTimeout < time.Second || j.FetchTimeout > 30*time.Second || j.RefreshInterval < 10*time.Second || j.MaxKeyAge < j.RefreshInterval || j.MaxKeyAge > 24*time.Hour || j.UnknownKIDRefreshInterval < time.Second || j.UnknownKIDRefreshInterval > time.Minute {
		return errors.New("invalid JWT cache or timeout settings")
	}
	if len(c.Headers.Mappings) == 0 || len(c.Headers.InjectPaths) == 0 {
		return errors.New("header mappings and inject_paths required")
	}
	seen := map[string]bool{}
	requiredIdentity := false
	for _, m := range c.Headers.Mappings {
		n := http.CanonicalHeaderKey(m.Name)
		// Limit output headers to dedicated identity namespace so mappings cannot
		// modify OAuth credentials, host, routing, or framing.
		if !validHeaderName(m.Name) || !strings.HasPrefix(n, "X-Remote-") || seen[n] || m.Claim == "" {
			return fmt.Errorf("invalid or duplicate identity mapping: %q", m.Name)
		}
		if m.Separator != "" && m.Separator != "," && m.Separator != ";" {
			return errors.New("separator must be comma or semicolon")
		}
		if m.Required && m.Claim == "sub" {
			requiredIdentity = true
		}
		seen[n] = true
	}
	if !requiredIdentity {
		return errors.New("a required sub claim mapping is mandatory")
	}
	for _, p := range c.Headers.InjectPaths {
		if !cleanPath(p) || p == "/" || isBackchannelPath(p) {
			return fmt.Errorf("invalid identity injection path %q", p)
		}
	}
	if c.Logging.Level != "debug" && c.Logging.Level != "info" && c.Logging.Level != "warn" && c.Logging.Level != "error" {
		return errors.New("invalid logging level")
	}
	if c.Logging.Format != "text" && c.Logging.Format != "json" {
		return errors.New("invalid logging format")
	}
	if e = listenerAddress(c.Metrics.Address, true); e != nil {
		return e
	}
	return nil
}
func loadTLS(l Listener) (*tls.Config, error) {
	cert, e := tls.LoadX509KeyPair(l.TLS.CertFile, l.TLS.KeyFile)
	if e != nil {
		return nil, e
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, nil
}
