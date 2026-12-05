package security

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var ErrNotImplemented = errors.New("TODO W09: security control not implemented")
var ErrUnauthenticated = errors.New("unauthenticated")
var ErrForbidden = errors.New("forbidden")

// MinTLSVersion is the documented minimum. TLS 1.3 removes legacy cipher
// suites and renegotiation; the contract requires at least TLS 1.2.
const MinTLSVersion = tls.VersionTLS13

func loadCA(caFile string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read CA bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("CA bundle contains no certificate")
	}
	return pool, nil
}

// ServerTLS loads the node key pair and the trust bundle. With requireClient
// (peer listener, gRPC) every client must present a certificate that chains
// to the CA. The client API (requireClient=false) uses server authentication
// plus JWT. Errors stop startup; there is never a cleartext fallback.
func ServerTLS(certFile, keyFile, caFile string, requireClient bool) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load node key pair: %w", err)
	}
	pool, err := loadCA(caFile)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: MinTLSVersion}
	if requireClient {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	}
	return cfg, nil
}

// ClientTLS configures a peer client: explicit trusted CA, the expected server
// name (checked against the certificate's SANs) and the node's own
// certificate for mutual TLS. InsecureSkipVerify stays false.
func ClientTLS(certFile, keyFile, caFile, serverName string) (*tls.Config, error) {
	if serverName == "" {
		return nil, errors.New("expected server name required")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load node key pair: %w", err)
	}
	pool, err := loadCA(caFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: pool, ServerName: serverName, MinVersion: MinTLSVersion}, nil
}

// Node identity: one URI SAN spiffe://cw2.local/<node-id> in a verified
// certificate. The Common Name is not an identity.
const TrustDomain = "cw2.local"

var nodeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// IdentityFromCert returns the node ID carried by exactly one spiffe URI SAN
// in the trust domain.
func IdentityFromCert(c *x509.Certificate) (string, error) {
	var id string
	for _, u := range c.URIs {
		if u.Scheme != "spiffe" {
			continue
		}
		if id != "" {
			return "", errors.New("certificate carries more than one spiffe identity")
		}
		got, err := identityFromURI(u)
		if err != nil {
			return "", err
		}
		id = got
	}
	if id == "" {
		return "", errors.New("certificate has no spiffe node identity")
	}
	return id, nil
}

func identityFromURI(u *url.URL) (string, error) {
	if u.Host != TrustDomain || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("identity outside trust domain %s", TrustDomain)
	}
	id := strings.TrimPrefix(u.Path, "/")
	if !nodeIDPattern.MatchString(id) {
		return "", errors.New("malformed node identity")
	}
	return id, nil
}

// VerifiedPeerID returns the identity of the verified leaf certificate of a
// TLS connection, or an error if verification did not take place.
func VerifiedPeerID(cs tls.ConnectionState) (string, error) {
	if len(cs.VerifiedChains) == 0 || len(cs.VerifiedChains[0]) == 0 {
		return "", ErrUnauthenticated
	}
	return IdentityFromCert(cs.VerifiedChains[0][0])
}

// LocalIdentity reads the identity of this node's own certificate file.
func LocalIdentity(certFile string) (string, error) {
	data, err := os.ReadFile(certFile)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("no certificate in file")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	return IdentityFromCert(leaf)
}
