package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

type identityKey struct{}

type Bridge struct {
	cfg       Config
	keys      *keyCache
	auth      *authenticator
	proxy     *httputil.ReverseProxy
	metrics   *metrics
	log       *slog.Logger
	cidrs     []netip.Prefix
	appCIDRs  []netip.Prefix
	upstream  *url.URL
	transport *http.Transport
}

func New(c Config, version string, log *slog.Logger) (*Bridge, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	m := newMetrics(version)
	k, e := newKeyCache(c.Authentication.JWT, m, log)
	if e != nil {
		return nil, e
	}
	target, _ := url.Parse(c.Upstream.URL)
	issuer, _ := url.Parse(c.PublicIssuer)
	tr, e := transportWithCA(c.Upstream.CAFile)
	if e != nil {
		return nil, e
	}
	b := &Bridge{cfg: c, keys: k, auth: newAuthenticator(k, &c), metrics: m, log: log, upstream: target, transport: tr}
	for _, s := range c.Listeners.Backchannel.AllowedCIDRs {
		p, _ := netip.ParsePrefix(s)
		b.cidrs = append(b.cidrs, p)
	}
	for _, s := range c.Listeners.Application.AllowedCIDRs {
		p, _ := netip.ParsePrefix(s)
		b.appCIDRs = append(b.appCIDRs, p)
	}
	b.proxy = &httputil.ReverseProxy{Transport: tr,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = issuer.Host
			scrub(r.Out.Header, c.Authentication.JWT.Header)
			r.Out.Header.Set("X-Forwarded-Host", issuer.Host)
			r.Out.Header.Set("X-Forwarded-Proto", "https")
			if v, ok := r.In.Context().Value(identityKey{}).(http.Header); ok {
				for k, values := range v {
					r.Out.Header[k] = slices.Clone(values)
				}
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, e error) {
			m.upstreamErrors.Inc()
			log.Warn("upstream request failed")
			writeError(w, http.StatusBadGateway)
		},
		// Avoid ReverseProxy logging arbitrary upstream errors containing URLs,
		// authorization codes or credentials. ErrorHandler uses a safe message.
		ErrorLog: stdlog.New(io.Discard, "", 0),
	}
	return b, nil
}
func scrub(h http.Header, assertion string) {
	for k := range h {
		low := strings.ToLower(k)
		if strings.EqualFold(k, assertion) || strings.HasPrefix(low, "x-remote-") || strings.HasPrefix(low, "x-teleport-") || strings.HasPrefix(low, "x-forwarded-") || low == "forwarded" || low == "teleport-jwt-assertion" || low == "cf-access-token" {
			delete(h, k)
		}
	}
}
func isBackchannelPath(p string) bool {
	return p == "/.well-known/openid-configuration" || p == "/keys" || p == "/token" || p == "/userinfo"
}
func backchannelAllowed(method, p string, allowUserinfo bool) bool {
	switch p {
	case "/.well-known/openid-configuration", "/keys":
		return method == http.MethodGet
	case "/token":
		return method == http.MethodPost
	case "/userinfo":
		return allowUserinfo && (method == http.MethodGet || method == http.MethodPost)
	default:
		return false
	}
}
func allowedPeer(remote string, cidrs []netip.Prefix) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range cidrs {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
func writeError(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, http.StatusText(status), status)
}
func safeRequest(r *http.Request) bool {
	p := r.URL.Path
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		return false
	}
	return r.URL.Scheme == "" && r.URL.Host == "" && r.URL.Opaque == "" && r.URL.RawPath == "" && cleanPath(p) && !strings.Contains(r.URL.EscapedPath(), "%") && r.Method != http.MethodConnect && r.Header.Get("Upgrade") == ""
}
func (b *Bridge) application(w http.ResponseWriter, r *http.Request) {
	if len(b.appCIDRs) > 0 && !allowedPeer(r.RemoteAddr, b.appCIDRs) {
		writeError(w, 403)
		return
	}
	if !safeRequest(r) || r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodHead {
		writeError(w, 400)
		return
	}
	claims, e := b.auth.verify(r.Context(), r.Header)
	if e != nil {
		reason := "invalid_assertion"
		status := http.StatusUnauthorized
		if errors.Is(e, errKeysUnavailable) {
			reason = "keys_unavailable"
			status = http.StatusServiceUnavailable
		}
		b.metrics.authFailure.WithLabelValues(reason).Inc()
		writeError(w, status)
		return
	}
	b.metrics.authSuccess.Inc()
	if p := strings.TrimSuffix(r.URL.Path, "/"); p == "/token" || p == "/userinfo" {
		writeError(w, 404)
		return
	}
	scrub(r.Header, b.cfg.Authentication.JWT.Header)
	// Browser authorization and callback requests do not carry OAuth client
	// credentials; the machine token endpoints are reached on the backchannel.
	r.Header.Del("Authorization")
	if slices.Contains(b.cfg.Headers.InjectPaths, r.URL.Path) {
		h, e := identityHeaders(claims, b.cfg.Headers.Mappings)
		if e != nil {
			b.metrics.authFailure.WithLabelValues("claim_mapping").Inc()
			writeError(w, 403)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), identityKey{}, h))
	}
	b.proxy.ServeHTTP(w, r)
}
func (b *Bridge) backchannel(w http.ResponseWriter, r *http.Request) {
	if !allowedPeer(r.RemoteAddr, b.cidrs) {
		writeError(w, 403)
		return
	}
	if !safeRequest(r) {
		writeError(w, 400)
		return
	}
	if !backchannelAllowed(r.Method, r.URL.Path, b.cfg.Listeners.Backchannel.AllowUserinfo) {
		writeError(w, 404)
		return
	}
	scrub(r.Header, b.cfg.Authentication.JWT.Header)
	// OAuth client Basic auth and userinfo bearer tokens are intentionally
	// preserved on this listener; Dex validates the grant and credentials.
	b.proxy.ServeHTTP(w, r)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if code >= 200 && w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(p)
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (b *Bridge) instrument(listener string, f http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		f(sw, r)
		status := sw.status
		if status == 0 {
			status = 200
		}
		d := time.Since(start)
		b.metrics.requests.WithLabelValues(listener, fmt.Sprintf("%dxx", status/100)).Inc()
		b.metrics.duration.WithLabelValues(listener).Observe(d.Seconds())
		// Never log paths, queries, headers, claims, or remote credentials.
		b.log.Debug("request complete", "listener", listener, "status", status, "duration_ms", d.Milliseconds())
	})
}
func (b *Bridge) ApplicationHandler() http.Handler  { return b.instrument("application", b.application) }
func (b *Bridge) BackchannelHandler() http.Handler  { return b.instrument("backchannel", b.backchannel) }
func (b *Bridge) Refresh(ctx context.Context) error { return b.keys.refresh(ctx, false) }
func (b *Bridge) RunRefresh(ctx context.Context)    { b.keys.run(ctx) }
func (b *Bridge) MonitoringHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, 405)
			return
		}
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, 405)
			return
		}
		if !b.keys.ready() {
			writeError(w, 503)
			return
		}
		d := net.Dialer{Timeout: time.Second}
		conn, e := d.DialContext(r.Context(), "tcp", b.upstream.Host)
		if e != nil {
			writeError(w, 503)
			return
		}
		conn.Close()
		w.Write([]byte("ready\n"))
	})
	if b.cfg.Metrics.Enabled {
		mux.Handle("/metrics", b.metrics.handler())
	}
	return mux
}
func (b *Bridge) Close() { b.transport.CloseIdleConnections(); b.keys.client.CloseIdleConnections() }
