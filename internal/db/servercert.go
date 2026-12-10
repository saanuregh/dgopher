package db

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// ServerCertificate is the certificate a server presents, as the user
// compares it before pinning it.
type ServerCertificate struct {
	// Fingerprint is the SHA-256 of its DER form, as
	// Config.TLSFingerprint keeps it.
	Fingerprint string
	Subject     string
	SelfSigned  bool
	NotAfter    time.Time
}

// ReadServerCertificate reads the certificate cfg's server presents, by
// the route a connect takes, its SSH tunnel or proxy, without trusting
// it: what it says is for the user to compare. knownHosts are as Open's.
func ReadServerCertificate(ctx context.Context, cfg Config, knownHosts []string) (ServerCertificate, error) {
	dial, tunnel, err := dialRoute(ctx, &cfg, knownHosts)
	if err != nil {
		return ServerCertificate{}, redact(err, cfg)
	}
	if tunnel != nil {
		defer tunnel.Close()
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.port()))
	conn, err := dial(ctx, addr)
	if err != nil {
		return ServerCertificate{}, redact(err, cfg)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	// Nothing is verified: the user is to compare what it presents.
	tc := tls.Client(conn, &tls.Config{ServerName: cfg.Host, InsecureSkipVerify: true}) //nolint:gosec // read to be compared, not trusted
	if err := tc.HandshakeContext(ctx); err != nil {
		// A plain server answers what is not TLS, or hangs up.
		var header tls.RecordHeaderError
		if errors.As(err, &header) || errors.Is(err, io.EOF) {
			return ServerCertificate{}, fmt.Errorf("%s answered without TLS: is TLS on for this server?", addr)
		}
		return ServerCertificate{}, err
	}
	leaf := tc.ConnectionState().PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	return ServerCertificate{Fingerprint: hex.EncodeToString(sum[:]), Subject: leaf.Subject.String(),
		SelfSigned: leaf.CheckSignatureFrom(leaf) == nil, NotAfter: leaf.NotAfter}, nil
}
