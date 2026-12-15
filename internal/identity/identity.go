// Package identity manages a node's long-lived key pair and self-signed
// certificate. The node ID is derived from the public key, so a certificate
// can be reissued without changing who the node is.
//
// ECDSA P-256 is used rather than Ed25519 because browsers still refuse
// Ed25519 server certificates, and the same certificate serves the admin UI.
package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	keyFile  = "node.key"
	certFile = "node.crt"
)

// Identity is a node's key, certificate and derived ID.
type Identity struct {
	ID   string
	Cert tls.Certificate
	Leaf *x509.Certificate
}

// Short returns the first 8 characters of the ID, used for display and
// default hostnames.
func (i *Identity) Short() string { return i.ID[:8] }

// IDFromCert derives a node ID from a certificate's public key.
func IDFromCert(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:16])
}

// LoadOrCreate loads the identity in dir, creating it on first use.
func LoadOrCreate(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	kp := filepath.Join(dir, keyFile)
	cp := filepath.Join(dir, certFile)

	key, err := loadKey(kp)
	if errors.Is(err, os.ErrNotExist) {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err := writeFileAtomic(kp, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			return nil, err
		}
		_ = os.Remove(cp) // a cert for some other key is useless
	} else if err != nil {
		return nil, err
	}

	certDER, err := loadCert(cp, key)
	if err != nil {
		certDER, err = issue(key)
		if err != nil {
			return nil, err
		}
		if err := writeFileAtomic(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), 0o644); err != nil {
			return nil, err
		}
	}
	leaf, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}
	return &Identity{
		ID:   IDFromCert(leaf),
		Cert: tls.Certificate{Certificate: [][]byte{certDER}, PrivateKey: key, Leaf: leaf},
		Leaf: leaf,
	}, nil
}

func loadKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: no PEM block", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an ECDSA key", path)
	}
	return ek, nil
}

// loadCert returns the stored certificate only if it matches key.
func loadCert(path string, key *ecdsa.PrivateKey) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("no PEM block")
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) {
		return nil, errors.New("certificate does not match key")
	}
	return blk.Bytes, nil
}

func issue(key *ecdsa.PrivateKey) ([]byte, error) {
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(spki)
	short := hex.EncodeToString(sum[:4])
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	name := "trellis-" + short
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name, Organization: []string{"Trellis mesh node"}},
		DNSNames:     []string{name, name + ".lan", name + ".local"},
		// The device clock may be unset at first boot; backdate generously.
		NotBefore:             time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	return x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// PinnedClientConfig returns a TLS client config that authenticates the
// server solely by its node ID and presents our certificate.
func (i *Identity) PinnedClientConfig(serverID string) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{i.Cert},
		MinVersion:   tls.VersionTLS13,
		// Chain verification is replaced by key pinning below; these are
		// self-signed node certificates with no CA.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("server presented no certificate")
			}
			if serverID == "" {
				return errors.New("no server id to pin")
			}
			if got := IDFromCert(cs.PeerCertificates[0]); got != serverID {
				return fmt.Errorf("server identity %s does not match pinned %s", got, serverID)
			}
			return verifySelfSigned(cs.PeerCertificates[0])
		},
	}
}

// PeerID extracts and checks the client certificate on a server connection.
// It returns "" if no usable certificate was presented.
func PeerID(cs *tls.ConnectionState) string {
	if cs == nil || len(cs.PeerCertificates) == 0 {
		return ""
	}
	c := cs.PeerCertificates[0]
	if verifySelfSigned(c) != nil {
		return ""
	}
	return IDFromCert(c)
}

// verifySelfSigned rejects certificates not signed by their own key. TLS
// already proved possession of the private key during the handshake, so this
// is hygiene rather than authentication: node certificates are always
// self-signed, and anything else is not one of ours.
func verifySelfSigned(c *x509.Certificate) error {
	return c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature)
}
