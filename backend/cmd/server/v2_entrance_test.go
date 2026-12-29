package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCertificateSnapshotRejectsIncompleteAndExpiredUpdate(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	d := t.TempDir()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	rootRaw, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootRaw)
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(d, "ca.pem")
	cert := filepath.Join(d, "fullchain.pem")
	key := filepath.Join(d, "key.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootRaw}), 0644); err != nil {
		t.Fatal(err)
	}
	create := func(serial int64, start, end time.Time, ip string) {
		t.Helper()
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), NotBefore: start, NotAfter: end, IPAddresses: []net.IP{net.ParseIP(ip)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		b, err := x509.CreateCertificate(rand.Reader, leaf, root, &k.PublicKey, rootKey)
		if err != nil {
			t.Fatal(err)
		}
		kb, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b}), 0644); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0600); err != nil {
			t.Fatal(err)
		}
	}
	create(2, now.Add(-time.Minute), now.Add(time.Hour), "127.0.0.1")
	c, err := newV2Certificate(cert, key, ca, []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if !c.config().SessionTicketsDisabled {
		t.Fatal("every new handshake must select the current valid certificate")
	}
	original, err := c.current(now)
	if err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if e := c.refresh(now); e == nil {
			t.Fatal("invalid candidate certificate was accepted")
		}
		desc, e := c.current(now)
		if e != nil || desc != original {
			t.Fatal("last known valid certificate was not retained")
		}
	}
	create(3, now.Add(-time.Hour), now.Add(-time.Minute), "127.0.0.1")
	reject()
	create(4, now.Add(-time.Minute), now.Add(time.Hour), "127.0.0.2")
	reject()
	create(5, now.Add(-time.Minute), now.Add(time.Hour), "127.0.0.1")
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Chmod(key, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("partial synthetic key"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if _, e := c.current(now.Add(2 * time.Hour)); e == nil {
		t.Fatal("expired retained certificate remained active")
	}
	create(6, now.Add(-time.Minute), now.Add(3*time.Hour), "127.0.0.1")
	if err := c.refresh(now); err != nil {
		t.Fatal(err)
	}
	if desc, e := c.current(now.Add(2 * time.Hour)); e != nil || desc.Leaf.SerialNumber.Int64() != 6 {
		t.Fatal("new valid replacement not active")
	}
}

func testV2EntranceEnv(t *testing.T, port string) map[string]string {
	t.Helper()
	if port == "" {
		port = "8080"
	}
	now := time.Now().Truncate(time.Second)
	d := t.TempDir()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	rootRaw, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootRaw)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafRaw, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(d, "ca.pem")
	certPath := filepath.Join(d, "fullchain.pem")
	keyPath := filepath.Join(d, "key.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootRaw}), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafRaw}), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: leafKeyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"PORT":                 port,
		"YLREADER_V2_BIND":     "127.0.0.1",
		"YLREADER_V2_ORIGIN":   "https://127.0.0.1:" + port,
		"YLREADER_V2_TLS_CERT": certPath,
		"YLREADER_V2_TLS_KEY":  keyPath,
		"YLREADER_V2_READY_CA": caPath,
	}
}
