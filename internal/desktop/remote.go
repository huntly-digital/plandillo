package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// BadAddress says why an address cannot be shown in the window; the /api/desktop/connect route answers it with 400.
type BadAddress string

func (e BadAddress) Error() string { return string(e) }

// CheckRemote normalizes raw to an origin and checks that a Plandillo installation answers there. Only https is
// accepted, except on loopback: the session cookie and passwords must not cross the network in the clear.
func CheckRemote(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", BadAddress("enter the address of the installation, for example https://plan.example.com")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", BadAddress("the address must look like https://plan.example.com")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return "", BadAddress("use https; plain http is allowed only for 127.0.0.1 and localhost")
	}
	origin := u.Scheme + "://" + u.Host
	if err := probe(ctx, origin); err != nil {
		return "", err
	}
	return origin, nil
}

// IsPlandillo reports whether a Plandillo server answers at origin (scheme://host:port).
func IsPlandillo(ctx context.Context, origin string) bool {
	return probe(ctx, origin) == nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// probe asks origin/api/auth/me and accepts the planner's own answers: the mode (local, or selfhost with its setup
// flag) or 401 "not logged in". A redirect to another host is refused: the window must land on the origin given.
func probe(ctx context.Context, origin string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/auth/me", nil)
	if err != nil {
		return BadAddress(err.Error())
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Host != via[0].URL.Host {
			return fmt.Errorf("redirects to %s", r.URL.Host)
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return BadAddress(fmt.Sprintf("%s does not answer: %v", origin, err))
	}
	defer func() { _ = res.Body.Close() }()
	var body struct {
		Mode  string `json:"mode"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	notPlandillo := BadAddress(fmt.Sprintf("%s does not answer like Plandillo (HTTP %d)", origin, res.StatusCode))
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") ||
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) != nil {
		return notPlandillo
	}
	switch {
	case res.StatusCode == 200 && (body.Mode == "local" || body.Mode == "selfhost"):
		return nil
	case res.StatusCode == 401 && body.Error != nil && body.Error.Code == "unauthorized":
		return nil
	}
	return notPlandillo
}
