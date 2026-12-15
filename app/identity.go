package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type identity struct {
	Public []byte
	Sealed []byte
}

// Windows DPAPI ties each private key to its own Windows user account.
func protect(src []byte, encrypt bool) ([]byte, error) {
	if len(src) == 0 {
		return nil, errors.New("missing key")
	}
	input := windows.DataBlob{Size: uint32(len(src)), Data: &src[0]}
	var out windows.DataBlob
	op := windows.CryptProtectData
	if !encrypt {
		if err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
			return nil, err
		}
	} else if err := op(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func readIdentity(create bool) (id identity, err error) {
	raw, err := os.ReadFile("identity.json")
	if err == nil {
		return id, json.Unmarshal(raw, &id)
	}
	if !create || !os.IsNotExist(err) {
		return id, err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return id, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return id, err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, DNSNames: []string{"fast-proxy.local"}}
	id.Public, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return id, err
	}
	id.Sealed, err = protect(priv, true)
	if err != nil {
		return id, err
	}
	out, err := json.Marshal(id)
	if err != nil {
		return id, err
	}
	f, err := os.OpenFile("identity.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return id, err
	}
	_, err = f.Write(out)
	closeErr := f.Close()
	return id, errors.Join(err, closeErr)
}

func tlsSettings(server bool) (*tls.Config, error) {
	id, err := readIdentity(false)
	if err != nil {
		return nil, err
	}
	key, err := protect(id.Sealed, false)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid private key")
	}
	raw, err := os.ReadFile("peer.cert")
	if err != nil {
		return nil, err
	}
	peer, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, err
	}
	crt, err := x509.ParseCertificate(peer)
	if err != nil {
		return nil, fmt.Errorf("invalid peer certificate: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(crt)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"fast-proxy/3", "fast-proxy/2"}, Certificates: []tls.Certificate{{Certificate: [][]byte{id.Public}, PrivateKey: ed25519.PrivateKey(key)}}}
	if server {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	} else {
		cfg.ServerName = "fast-proxy.local"
		cfg.RootCAs = pool
	}
	return cfg, nil
}
