package db

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/servers"
)

// oracleTLSConfig reaches the test server's TCPS listener (compose.yaml),
// whose certificate names localhost alone; oracleMTLSPort's asks for a
// client certificate of the test CA too.
var oracleTLSConfig = Config{Name: "oracle-tls", Engine: Oracle, Host: "localhost", Port: servers.OracleTCPS.Port, User: servers.OracleTCPS.User,
	Password: servers.OracleTCPS.Password, Database: servers.OracleTCPS.Database}

var oracleMTLSPort = servers.OracleMTLS.Port

// writeWallet writes an auto-login wallet into a folder of its own and
// returns the folder.
func writeWallet(t *testing.T, key *rsa.PrivateKey, cert *x509.Certificate, trusted ...*x509.Certificate) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cwallet.sso"), oracleWallet(t, key, cert, trusted...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// writePEM writes a certificate's and its key's PEM files and returns
// their paths.
func writePEM(t *testing.T, cert *x509.Certificate, key *rsa.PrivateKey) (string, string) {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// A wallet as Oracle's tools write it gives the connection the
// certificates it trusts and the client certificate it logs in with.
func TestOracleWalletRead(t *testing.T) {
	ca, caKey := rsaCertificate(t, "a CA", 0, nil, nil)
	client, clientKey := rsaCertificate(t, "dgopher", x509.ExtKeyUsageClientAuth, ca, caKey)
	tc, err := withOracleWallet(&tls.Config{}, writeWallet(t, clientKey, client, ca))
	if err != nil {
		t.Fatal(err)
	}
	if len(tc.Certificates) != 1 || !tc.Certificates[0].Leaf.Equal(client) {
		t.Fatalf("client certificates %v", tc.Certificates)
	}
	if _, err := client.Verify(x509.VerifyOptions{Roots: tc.RootCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("the wallet's CA is not trusted: %v", err)
	}
	tc, err = withOracleWallet(&tls.Config{}, writeWallet(t, nil, nil, ca))
	if err != nil || len(tc.Certificates) != 0 {
		t.Fatalf("a wallet of trusted certificates alone: %v %v", tc.Certificates, err)
	}
}

// TLS modes, CA files, wallets and client certificates against the test
// server's TCPS listeners: verify-full refuses a certificate that names
// another host, or of a CA the connection does not trust.
func TestOracleTLS(t *testing.T) {
	servers.Integration(t)
	optionalserver.SkipUnless(t, "oracle-tcps")
	optionalserver.SkipUnless(t, "oracle-tcps-mtls")
	ctx := context.Background()
	ca, caKey := oracleTestCA(t)
	caFile := filepath.Join(oracleTLSDir, "ca.pem")
	client, clientKey := rsaCertificate(t, "dgopher", x509.ExtKeyUsageClientAuth, ca, caKey)
	certFile, keyFile := writePEM(t, client, clientKey)
	other, _ := rsaCertificate(t, "another CA", 0, nil, nil)
	caWallet := writeWallet(t, nil, nil, ca)
	clientWallet := writeWallet(t, clientKey, client, ca)
	for _, c := range []struct {
		name   string
		change func(*Config)
		err    string
	}{
		{name: "require", change: func(c *Config) { c.TLS = TLSRequire }},
		{name: "verify-full with the CA", change: func(c *Config) { c.TLS, c.CAFile = TLSVerifyFull, caFile }},
		{name: "verify-full of another host", change: func(c *Config) { c.TLS, c.CAFile, c.Host = TLSVerifyFull, caFile, "127.0.0.1" },
			err: "certificate for 127.0.0.1"},
		{name: "verify-full of an unknown CA", change: func(c *Config) { c.TLS = TLSVerifyFull }, err: "unknown authority"},
		{name: "wallet with the CA", change: func(c *Config) { c.TLS, c.Oracle.Wallet = TLSVerifyFull, caWallet }},
		{name: "wallet of another host", change: func(c *Config) { c.TLS, c.Oracle.Wallet, c.Host = TLSVerifyFull, caWallet, "127.0.0.1" },
			err: "certificate for 127.0.0.1"},
		{name: "wallet of another CA", change: func(c *Config) { c.TLS, c.Oracle.Wallet = TLSVerifyFull, writeWallet(t, nil, nil, other) },
			err: "unknown authority"},
		{name: "client certificate asked, none given", change: func(c *Config) { c.TLS, c.CAFile, c.Port = TLSVerifyFull, caFile, oracleMTLSPort },
			err: "certificate required"},
		{name: "client certificate files", change: func(c *Config) {
			c.TLS, c.CAFile, c.CertFile, c.KeyFile, c.Port = TLSVerifyFull, caFile, certFile, keyFile, oracleMTLSPort
		}},
		{name: "client certificate in the wallet", change: func(c *Config) { c.TLS, c.Oracle.Wallet, c.Port = TLSVerifyFull, clientWallet, oracleMTLSPort }},
		{name: "client certificate in the wallet, require", change: func(c *Config) { c.TLS, c.Oracle.Wallet, c.Port = TLSRequire, clientWallet, oracleMTLSPort }},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := oracleTLSConfig
			c.change(&cfg)
			d, err := Open(ctx, cfg, nil)
			if c.err != "" {
				if err == nil {
					d.Close()
					t.Fatalf("connected, want an error saying %q", c.err)
				}
				if !strings.Contains(err.Error(), c.err) {
					t.Fatalf("%v, want an error saying %q", err, c.err)
				}
				t.Log(err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			var protocol, service string
			if err := d.SQL.QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV', 'NETWORK_PROTOCOL'), SYS_CONTEXT('USERENV', 'SERVICE_NAME') FROM dual").
				Scan(&protocol, &service); err != nil {
				t.Fatal(err)
			}
			if !strings.EqualFold(protocol, "tcps") || !strings.EqualFold(service, "FREEPDB1") || d.TLSState() != "TLS" {
				t.Fatalf("protocol %q, service %q, TLS state %q", protocol, service, d.TLSState())
			}
		})
	}
}

// verify-full checks the host the connection names through an SSH tunnel
// or a proxy too, not the local address the driver dials.
func TestOracleTLSThroughRoutes(t *testing.T) {
	servers.Integration(t)
	optionalserver.SkipUnless(t, "oracle-tcps")
	ctx := context.Background()
	socks := proxytest.SOCKS5(t, "proxy-user", "proxy-pass")
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	routes := map[string]func(*Config){
		"ssh": func(c *Config) {
			c.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
		},
		"socks5": func(c *Config) {
			c.Proxy = ProxyConfig{Kind: socks.Kind, Host: socks.Host, Port: socks.Port, User: socks.User, Password: socks.Password}
		},
	}
	for name, route := range routes {
		cfg := oracleTLSConfig
		cfg.TLS, cfg.CAFile = TLSVerifyFull, filepath.Join(oracleTLSDir, "ca.pem")
		route(&cfg)
		d, err := Open(ctx, cfg, []string{known})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var protocol string
		err = d.SQL.QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV', 'NETWORK_PROTOCOL') FROM dual").Scan(&protocol)
		d.Close()
		if err != nil || !strings.EqualFold(protocol, "tcps") || d.route == nil {
			t.Fatalf("%s: %q %v, route %v", name, protocol, err, d.route)
		}
		cfg.Host = "127.0.0.1"
		d, err = Open(ctx, cfg, []string{known})
		if err == nil {
			d.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "certificate for 127.0.0.1") {
			t.Fatalf("%s: another host's name: %v", name, err)
		}
		t.Logf("%s: %v", name, err)
	}
}

func TestParseOracleWalletBoundsAndAdversarial(t *testing.T) {
	ca, caKey := rsaCertificate(t, "test CA", 0, nil, nil)
	client, clientKey := rsaCertificate(t, "client", x509.ExtKeyUsageClientAuth, ca, caKey)

	t.Run("adversarial headers and bounds rejected without panic", func(t *testing.T) {
		hdr := func(ver byte, hdrVer, size uint32, num3 byte, tail ...byte) []byte {
			b := []byte{0xa1, 0xf8, 0x4e, ver}
			b = binary.BigEndian.AppendUint32(b, hdrVer)
			b = binary.BigEndian.AppendUint32(b, size)
			b = append(b, num3)
			return append(b, tail...)
		}

		cases := []struct {
			name string
			data []byte
		}{
			{name: "empty", data: nil},
			{name: "truncated 12 bytes", data: make([]byte, 12)},
			{name: "bad magic", data: append([]byte{0, 0, 0, 54, 0, 0, 0, 6, 0, 0, 0, 33, 6}, make([]byte, 40)...)},
			{name: "bad version", data: hdr(99, 6, 33, 6, make([]byte, 32)...)},
			{name: "bad headerVersion", data: hdr(54, 7, 33, 6, make([]byte, 32)...)},
			{name: "bad num3", data: hdr(54, 6, 33, 9, make([]byte, 32)...)},
			{name: "num3=6 size=0xFFFFFFFF", data: hdr(54, 6, 0xFFFFFFFF, 6, make([]byte, 48)...)},
			{name: "num3=6 size<17", data: hdr(54, 6, 16, 6, make([]byte, 48)...)},
			{name: "num3=6 size==17 (zero passwordLen)", data: hdr(54, 6, 17, 6, make([]byte, 48)...)},
			{name: "num3=6 passwordLen>4096", data: hdr(54, 6, 17+4112, 6, make([]byte, 4128)...)},
			{name: "num3=6 passwordLen not block-aligned", data: hdr(54, 6, 17+15, 6, make([]byte, 48)...)},
			{name: "num3=6 truncated password", data: hdr(54, 6, 17+32, 6, make([]byte, 20)...)},
			{name: "num3=0x35 truncated", data: hdr(54, 6, 0, 0x35, make([]byte, 20)...)},
			{name: "num3=0x35 bad hex", data: hdr(54, 6, 0, 0x35, bytes.Repeat([]byte{'z'}, 16+0x30)...)},
			{name: "num3=5 invalid pfx", data: hdr(54, 6, 0, 5, 0x01, 0x02)},
			{name: "pfx version < 2", data: buildTestWallet(t, testWalletSpec{pfxVersion: 1, trusted: []*x509.Certificate{ca}})},
			{name: "no encryptedData", data: buildTestWallet(t, testWalletSpec{noEncryptedData: true, trusted: []*x509.Certificate{ca}})},
			{name: "huge PBES2 iterations", data: buildTestWallet(t, testWalletSpec{useRawIter: true, iterations: 1_000_001, trusted: []*x509.Certificate{ca}})},
			{name: "zero PBES2 iterations", data: buildTestWallet(t, testWalletSpec{useRawIter: true, iterations: 0, trusted: []*x509.Certificate{ca}})},
			{name: "huge PBES2 salt", data: buildTestWallet(t, testWalletSpec{useRawSalt: true, salt: make([]byte, 1025), trusted: []*x509.Certificate{ca}})},
			{name: "bad PBES2 IV length", data: buildTestWallet(t, testWalletSpec{useRawIV: true, iv: make([]byte, 8), trusted: []*x509.Certificate{ca}})},
			{name: "empty ciphertext", data: buildTestWallet(t, testWalletSpec{rawCiphertext: []byte{}, trusted: []*x509.Certificate{ca}})},
			{name: "unaligned ciphertext", data: buildTestWallet(t, testWalletSpec{rawCiphertext: []byte{1, 2, 3}, trusted: []*x509.Certificate{ca}})},
			{name: "bad padding / garbage plaintext", data: buildTestWallet(t, testWalletSpec{rawCiphertext: bytes.Repeat([]byte{0xff}, 16), trusted: []*x509.Certificate{ca}})},
			{name: "empty 3DES salt", data: buildTestWallet(t, testWalletSpec{cipherOID: oidPBEWithSHAAnd3KeyTripleDESCBC, useRawSalt: true, salt: []byte{}, trusted: []*x509.Certificate{ca}})},
			{name: "huge 3DES iterations", data: buildTestWallet(t, testWalletSpec{cipherOID: oidPBEWithSHAAnd3KeyTripleDESCBC, useRawIter: true, iterations: 1_000_001, trusted: []*x509.Certificate{ca}})},
			{name: "DER 0x82 truncated > 64 bytes", data: buildTestWallet(t, testWalletSpec{rawPlaintext: []byte{0x30, 0x82, 0x10, 0x00, 0x05, 0x00}})},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := parseOracleWallet(tc.data); err == nil {
					t.Fatalf("%s: expected error, got nil", tc.name)
				}
			})
		}

		t.Run("RC2 rejected with clear error", func(t *testing.T) {
			for _, oid := range []asn1.ObjectIdentifier{oidPBEWithSHAAnd40BitRC2CBC, oidPBEWithSHAAnd128BitRC2CBC} {
				data := buildTestWallet(t, testWalletSpec{cipherOID: oid, trusted: []*x509.Certificate{ca}})
				_, err := parseOracleWallet(data)
				if err == nil || !strings.Contains(strings.ToUpper(err.Error()), "RC2") {
					t.Fatalf("RC2 (%s): got err %v, want RC2 unsupported error", oid, err)
				}
			}
		})

		t.Run("excessive bag count rejected", func(t *testing.T) {
			bags := make([]safeBag, 1025)
			dummy := explicit0(mustDER(t, []byte{1}))
			for i := range bags {
				bags[i] = safeBag{ID: oidSecretBag, Value: dummy}
			}
			data := buildTestWallet(t, testWalletSpec{extraBags: bags})
			if _, err := parseOracleWallet(data); err == nil {
				t.Fatal("expected error for >1024 bags, got nil")
			}
		})

		t.Run("excessive encrypted sections rejected", func(t *testing.T) {
			data := buildTestWallet(t, testWalletSpec{
				rawPlaintext:         []byte{0x30, 0x00},
				repeatEncryptedParts: maxWalletEncryptedParts + 1,
			})
			if _, err := parseOracleWallet(data); err == nil {
				t.Fatal("expected error for >64 encrypted sections, got nil")
			}
		})

		t.Run("cumulative PBE iteration budget enforced", func(t *testing.T) {
			data := buildTestWallet(t, testWalletSpec{
				useRawIter:           true,
				iterations:           900_000,
				rawCiphertext:        bytes.Repeat([]byte{0x00}, 16),
				repeatEncryptedParts: 3,
			})
			if _, err := parseOracleWallet(data); err == nil {
				t.Fatal("expected error when cumulative PBE iterations exceed budget, got nil")
			}
		})
	})

	t.Run("secretBag with huge index ignored without OOM", func(t *testing.T) {
		credVal := mustDER(t, struct {
			ID    string
			Value string
		}{ID: "oracle.security.client.username999999999", Value: "attacker"})
		secret := mustDER(t, struct {
			ID    asn1.ObjectIdentifier
			Value asn1.RawValue
		}{ID: oidTestSecretCred, Value: explicit0(credVal)})
		data := buildTestWallet(t, testWalletSpec{
			key:       clientKey,
			cert:      client,
			trusted:   []*x509.Certificate{ca},
			extraBags: []safeBag{{ID: oidSecretBag, Value: explicit0(secret)}},
		})
		w, err := parseOracleWallet(data)
		if err != nil {
			t.Fatalf("wallet with secretBag failed: %v", err)
		}
		if len(w.Certificates) != 2 || len(w.PrivateKeys) != 1 {
			t.Fatalf("got %d certs, %d keys; want 2 certs, 1 key", len(w.Certificates), len(w.PrivateKeys))
		}
	})

	t.Run("readOracleWallet rejects oversized and non-regular files", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := readOracleWallet(dir); err == nil {
			t.Fatal("readOracleWallet accepted a directory")
		}
		bigPath := filepath.Join(dir, "cwallet.sso")
		f, err := os.Create(bigPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(4<<20 + 1); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		if _, err := readOracleWallet(bigPath); err == nil {
			t.Fatal("readOracleWallet accepted >4 MiB file")
		}
	})

	t.Run("valid wallet variants", func(t *testing.T) {
		ecCert, ecKey := ecdsaCertificate(t, "ec-client", ca, caKey)
		t.Setenv("USER", "dgopher-test-user")

		variants := []struct {
			name     string
			spec     testWalletSpec
			wantLeaf *x509.Certificate
		}{
			{
				name:     "PBES2 AES-128-CBC HMAC-SHA1",
				spec:     testWalletSpec{cipherOID: oidAES128CBC, prfOID: oidHMACSHA1, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "PBES2 AES-128-CBC omitted PRF (default SHA1)",
				spec:     testWalletSpec{cipherOID: oidAES128CBC, omitPRF: true, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "PBES2 AES-192-CBC HMAC-SHA256",
				spec:     testWalletSpec{cipherOID: oidAES192CBC, prfOID: oidHMACSHA256, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "PBES2 AES-256-CBC HMAC-SHA256",
				spec:     testWalletSpec{cipherOID: oidAES256CBC, prfOID: oidHMACSHA256, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "3DES-CBC",
				spec:     testWalletSpec{cipherOID: oidPBEWithSHAAnd3KeyTripleDESCBC, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "num3=0x35 DES hex header",
				spec:     testWalletSpec{headerType: 0x35, cipherOID: oidAES256CBC, key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "autoLoginLocal version 56",
				spec:     testWalletSpec{version: 56, localUser: "dgopher-test-user", key: clientKey, cert: client, trusted: []*x509.Certificate{ca}},
				wantLeaf: client,
			},
			{
				name:     "ECDSA client key and cert",
				spec:     testWalletSpec{cipherOID: oidAES256CBC, key: ecKey, cert: ecCert, trusted: []*x509.Certificate{ca}},
				wantLeaf: ecCert,
			},
		}

		for _, v := range variants {
			t.Run(v.name, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "cwallet.sso"), buildTestWallet(t, v.spec), 0o600); err != nil {
					t.Fatal(err)
				}
				tc, err := withOracleWallet(&tls.Config{}, dir)
				if err != nil {
					t.Fatalf("withOracleWallet: %v", err)
				}
				if len(tc.Certificates) != 1 || !tc.Certificates[0].Leaf.Equal(v.wantLeaf) {
					t.Fatalf("client cert mismatch: got %d certs", len(tc.Certificates))
				}
				if _, err := v.wantLeaf.Verify(x509.VerifyOptions{Roots: tc.RootCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
					t.Fatalf("CA not trusted: %v", err)
				}
			})
		}

		t.Run("testdata server cwallet.sso", func(t *testing.T) {
			w, err := readOracleWallet(filepath.Join(oracleTLSDir, "server", "cwallet.sso"))
			if err != nil {
				t.Fatalf("reading testdata server cwallet.sso: %v", err)
			}
			if len(w.Certificates) == 0 || len(w.PrivateKeys) == 0 {
				t.Fatalf("testdata wallet had %d certs, %d keys", len(w.Certificates), len(w.PrivateKeys))
			}
		})
	})
}
