package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plandillo/internal/auth"
	"plandillo/internal/config"
	"plandillo/internal/store"
)

// Run answers on the listener it is given, with and without TLS, and stops within the shutdown budget once ctx ends.
func TestRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		tls  bool
	}{{"plain", false}, {"tls", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			raw := config.Config{Addr: "127.0.0.1:0", DB: filepath.Join(dir, "plandillo.db"), BackupDir: filepath.Join(dir, "backups"), AllowedHosts: []string{"localhost", "127.0.0.1"}}
			scheme := "http"
			if tc.tls {
				raw.TLSCert, raw.TLSKey = selfSigned(t, dir)
				scheme = "https"
			}
			cfg, err := config.Validate(raw)
			if err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("tcp", cfg.Addr)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- Run(ctx, cfg, ln, Options{}) }()
			client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
			// The listener is already bound, so the request waits in its backlog until Run serves.
			res, err := client.Get(scheme + "://" + ln.Addr().String() + "/healthz")
			if err != nil {
				select {
				case runErr := <-done:
					t.Fatalf("Run: %v (then %v)", runErr, err)
				case <-time.After(time.Second):
					t.Fatal(err)
				}
			}
			body, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != 200 || string(body) != "ok" {
				t.Fatalf("healthz: %d %q", res.StatusCode, body)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Run did not stop within 10 s of ctx ending")
			}
		})
	}
}

func TestListenAddrReplacesOnlyPortZero(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if got := listenAddr("127.0.0.1:0", ln); got != ln.Addr().String() {
		t.Fatalf("port 0 became %s, want %s", got, ln.Addr())
	}
	for _, addr := range []string{"127.0.0.1:7777", ":7777", "bogus"} {
		if got := listenAddr(addr, ln); got != addr {
			t.Fatalf("%s became %s", addr, got)
		}
	}
}

// selfSigned writes a certificate for 127.0.0.1 and returns the PEM file paths.
func selfSigned(t *testing.T, dir string) (cert, key string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "plandillo test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// The server must answer each protocol it offers: HTTP/1.1, h2c with prior knowledge (from a proxy) and HTTP/2 over TLS.
func TestServerProtocols(t *testing.T) {
	proto := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.Proto) })
	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	for _, tc := range []struct {
		name   string
		tls    bool
		client func(*httptest.Server) *http.Client
		want   string
	}{
		{"http/1.1", false, func(*httptest.Server) *http.Client { return &http.Client{} }, "HTTP/1.1"},
		{"h2c", false, func(*httptest.Server) *http.Client { return &http.Client{Transport: &http.Transport{Protocols: &h2c}} }, "HTTP/2.0"},
		{"h2 over tls", true, func(s *httptest.Server) *http.Client { return s.Client() }, "HTTP/2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(nil)
			srv.Config = newServer(context.Background(), "", proto)
			if tc.tls {
				srv.EnableHTTP2 = true
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			res, err := tc.client(srv).Get(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			body, err := io.ReadAll(res.Body)
			if err != nil || string(body) != tc.want {
				t.Fatalf("served %q (%v), want %s", body, err, tc.want)
			}
		})
	}
}

func TestSharedMaintenanceWritesOneInstallationBackup(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "planner.db")
	db, err := auth.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	base, err := store.Shared(db.Connection(), file)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.EnsureLocalUser(db.Connection())
	if err != nil {
		t.Fatal(err)
	}
	another := "Other"
	if _, err = base.ChangeSpace(t.Context(), owner, 0, store.SpaceChange{Name: &another}); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(dir, "snapshots")
	// A canceled loop still performs the startup backup before checking its timer.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	maintenanceShared(ctx, base, backups)
	files, err := filepath.Glob(filepath.Join(backups, "*.db"))
	if err != nil || len(files) != 1 {
		t.Fatal("expected one database snapshot", files, err)
	}
	err = base.ForOwner(1, owner).WithTx(t.Context(), func(tx *store.Tx) error {
		stamp, found, err := tx.Setting("last_backup_at")
		if err == nil && (!found || stamp == "") {
			t.Fatal("snapshot time missing")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
