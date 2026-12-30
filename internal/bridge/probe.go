package bridge

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"time"
)

// Probe checks the local process from a distroless container. Never forward
// monitoring requests through environment proxies or follow redirects.
func Probe(address, endpoint string) error {
	if endpoint != "healthz" && endpoint != "readyz" {
		return errors.New("probe must be healthz or readyz")
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return errors.New("probe requires a loopback IP and numeric port")
	}
	client := http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		Timeout:   2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get("http://" + address + "/" + endpoint)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d", endpoint, resp.StatusCode)
	}
	return nil
}
