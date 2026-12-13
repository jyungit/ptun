package main

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"os"
	"testing"
)

func TestMapping(t *testing.T) {
	id := []byte("abcdefghijkl")
	b, _ := hex.DecodeString("010100102112a4426162636465666768696a6b6c00200008000112342311a04780280000")
	ap, err := mapped(b, id)
	if err != nil || ap.String() != "2.3.4.5:13094" {
		t.Fatalf("decoded %s %v", ap, err)
	}
	for i := 0; i < len(b); i++ {
		if _, err := mapped(b[:i], id); err == nil {
			t.Fatalf("accepted truncated packet length %d", i)
		}
	}
	if _, err := mapped(b, bytes.Repeat([]byte{1}, 12)); err == nil {
		t.Fatal("accepted unrelated reply")
	}
}
func TestPairedCertificate(t *testing.T) {
	t.Chdir(t.TempDir())
	id, err := readIdentity(true)
	if err != nil {
		t.Fatal(err)
	}
	again, err := readIdentity(true)
	if err != nil || !bytes.Equal(id.Public, again.Public) {
		t.Fatal("identity should persist")
	}
	if err := os.WriteFile("peer.cert", []byte(base64.StdEncoding.EncodeToString(id.Public)), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := tlsSettings(false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := tlsSettings(true)
	if err != nil {
		t.Fatal(err)
	}
	crt, err := x509.ParseCertificate(c.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crt.Verify(x509.VerifyOptions{Roots: c.RootCAs, DNSName: c.ServerName}); err != nil {
		t.Fatal(err)
	}
	if _, err := crt.Verify(x509.VerifyOptions{Roots: s.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	if _, err := crt.Verify(x509.VerifyOptions{Roots: x509.NewCertPool()}); err == nil {
		t.Fatal("unpaired identity accepted")
	}
}
