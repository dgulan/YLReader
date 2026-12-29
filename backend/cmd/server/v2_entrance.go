package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"yreader/backend/internal/api"
)

type v2Certificate struct {
	certPath, keyPath string
	names             []string
	roots             *x509.CertPool
	live              atomic.Pointer[tls.Certificate]
}

func v2TLSRead(path string, key bool) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("TLS material unreadable")
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() || s.Size() > 1048576 || (key && s.Mode().Perm()&0037 != 0) {
		return nil, errors.New("unsafe TLS material type, size or key permissions")
	}
	b, err := io.ReadAll(io.LimitReader(f, 1048577))
	if err != nil || len(b) > 1048576 {
		return nil, errors.New("TLS material read failed")
	}
	return b, nil
}
func newV2Certificate(cert, key, ca string, names []string) (*v2Certificate, error) {
	c := &v2Certificate{certPath: cert, keyPath: key, names: names}
	if ca != "" {
		pem, err := v2TLSRead(ca, false)
		if err != nil {
			return nil, err
		}
		c.roots = x509.NewCertPool()
		if !c.roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("TLS CA material invalid")
		}
	}
	if err := c.refresh(time.Now()); err != nil {
		return nil, err
	}
	return c, nil
}
func (c *v2Certificate) refresh(now time.Time) error {
	pem, err := v2TLSRead(c.certPath, false)
	if err != nil {
		return err
	}
	key, err := v2TLSRead(c.keyPath, true)
	if err != nil {
		return err
	}
	pair, err := tls.X509KeyPair(pem, key)
	if err != nil {
		return errors.New("TLS certificate and key do not form a valid pair")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return errors.New("TLS leaf invalid")
	}
	chain := x509.NewCertPool()
	for _, raw := range pair.Certificate[1:] {
		crt, err := x509.ParseCertificate(raw)
		if err != nil {
			return errors.New("TLS chain invalid")
		}
		chain.AddCert(crt)
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return errors.New("TLS leaf is outside its validity period")
	}
	for _, name := range c.names {
		if _, err = leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: c.roots, Intermediates: chain, CurrentTime: now}); err != nil {
			return errors.New("TLS chain or endpoint SAN validation failed")
		}
	}
	pair.Leaf = leaf
	c.live.Store(&pair)
	return nil
}
func (c *v2Certificate) current(now time.Time) (*tls.Certificate, error) {
	p := c.live.Load()
	if p == nil || now.Before(p.Leaf.NotBefore) || !now.Before(p.Leaf.NotAfter) {
		return nil, errors.New("TLS active certificate unavailable or expired")
	}
	return p, nil
}
func (c *v2Certificate) config() *tls.Config {
	// A resumed handshake can otherwise skip certificate selection and
	// extend the life of a retired or expired certificate snapshot.
	return &tls.Config{MinVersion: tls.VersionTLS12, SessionTicketsDisabled: true, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return c.current(time.Now())
	}}
}
func (c *v2Certificate) watch(ctx context.Context, log *slog.Logger, entry string) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	bad := false
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := c.refresh(now); err != nil {
				if !bad {
					log.Warn("TLS update rejected; preserving last valid snapshot", "entry", entry, "reason", err.Error())
				}
				bad = true
			} else if bad {
				log.Info("TLS certificate update verified", "entry", entry)
				bad = false
			}
		}
	}
}

type v2Endpoint struct {
	addr     string
	entrance api.BrowserEntrance
	cert     *v2Certificate
}
type v2EntranceConfig struct {
	primary v2Endpoint
	public  *v2Endpoint
}

func v2Port(raw string) bool {
	n, err := strconv.Atoi(raw)
	return err == nil && n > 0 && n <= 65535 && strconv.Itoa(n) == raw
}
func v2Entrances() (v2EntranceConfig, error) {
	var conf v2EntranceConfig
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	bind := os.Getenv("YLREADER_V2_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	if !v2Port(port) || (bind != "127.0.0.1" && bind != "0.0.0.0") {
		return conf, errors.New("invalid primary HTTPS bind")
	}
	origins := []string{os.Getenv("YLREADER_V2_ORIGIN")}
	if extra := os.Getenv("YLREADER_V2_ADDITIONAL_ORIGINS"); extra != "" {
		origins = append(origins, strings.Split(extra, ",")...)
	}
	primary, err := api.NewBrowserEntrance(origins, net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return conf, err
	}
	ca := os.Getenv("YLREADER_V2_READY_CA")
	if ca == "" {
		return conf, errors.New("a private primary probe trust file is required")
	}
	cert, err := newV2Certificate(os.Getenv("YLREADER_V2_TLS_CERT"), os.Getenv("YLREADER_V2_TLS_KEY"), ca, primary.CertificateNames())
	if err != nil {
		return conf, err
	}
	conf.primary = v2Endpoint{net.JoinHostPort(bind, port), primary, cert}
	pop, pport, pc, pk, pca := os.Getenv("YLREADER_V2_PUBLIC_ORIGIN"), os.Getenv("YLREADER_V2_PUBLIC_PORT"), os.Getenv("YLREADER_V2_PUBLIC_TLS_CERT"), os.Getenv("YLREADER_V2_PUBLIC_TLS_KEY"), os.Getenv("YLREADER_V2_PUBLIC_TLS_CA")
	if pop == "" && pport == "" && pc == "" && pk == "" && pca == "" {
		return conf, nil
	}
	if pop == "" || !v2Port(pport) || pport == port || pc == "" || pk == "" {
		return conf, errors.New("incomplete or conflicting optional HTTPS listener")
	}
	public, err := api.NewBrowserEntrance([]string{pop}, "")
	if err != nil || primary.Overlaps(public) {
		return conf, errors.New("invalid or overlapping optional HTTPS origin")
	}
	crt, err := newV2Certificate(pc, pk, pca, public.CertificateNames())
	if err != nil {
		return conf, err
	}
	conf.public = &v2Endpoint{net.JoinHostPort(bind, pport), public, crt}
	return conf, nil
}
func v2HTTPServer(ep v2Endpoint, ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{Addr: ep.addr, Handler: h, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 * 1024, TLSConfig: ep.cert.config()}
}

// Bind both listeners before serving either. A failed optional bind never
// leaves a half-configured service up. Shared dependencies close only once.
func serveV2(ctx context.Context, main *http.Server, optional *http.Server) error {
	return serveV2WithDrain(ctx, main, optional, func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 30*time.Second)
	})
}

func serveV2WithDrain(ctx context.Context, main *http.Server, optional *http.Server, drainContext func() (context.Context, context.CancelFunc)) error {
	first, err := net.Listen("tcp4", main.Addr)
	if err != nil {
		return err
	}
	defer first.Close()
	if optional == nil {
		return serveUntilCanceledWithDrain(ctx, main, func() error { return main.ServeTLS(first, "", "") }, drainContext)
	}
	second, err := net.Listen("tcp4", optional.Addr)
	if err != nil {
		return err
	}
	defer second.Close()
	both, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	go func() {
		done <- serveUntilCanceledWithDrain(both, main, func() error { return main.ServeTLS(first, "", "") }, drainContext)
	}()
	go func() {
		done <- serveUntilCanceledWithDrain(both, optional, func() error { return optional.ServeTLS(second, "", "") }, drainContext)
	}()
	a := <-done
	cancel()
	b := <-done
	return errors.Join(a, b)
}
