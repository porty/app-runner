package redfish

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// LoadOrCreateCertificate returns the self-signed certificate every virtual
// BMC's Redfish service presents, generating it on first use. Certificate
// and key are kept together in one mode-0600 PEM file in App Runner's state
// so clients that pin the certificate keep working across restarts.
func LoadOrCreateCertificate(path string) (tls.Certificate, error) {
	if contents, err := os.ReadFile(path); err == nil {
		certificate, err := tls.X509KeyPair(contents, contents)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("load Redfish certificate %s: %w", path, err)
		}
		return certificate, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return tls.Certificate{}, err
	}
	contents, err := newSelfSignedPEM(time.Now())
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return tls.Certificate{}, err
	}
	temporary := path + ".new"
	if err := os.WriteFile(temporary, contents, 0o600); err != nil {
		return tls.Certificate{}, fmt.Errorf("write Redfish certificate: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return tls.Certificate{}, fmt.Errorf("write Redfish certificate: %w", err)
	}
	return tls.X509KeyPair(contents, contents)
}

func newSelfSignedPEM(now time.Time) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "App Runner virtual BMC", Organization: []string{"App Runner"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create Redfish certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	contents := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return append(contents, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})...), nil
}
