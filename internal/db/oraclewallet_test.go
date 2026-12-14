package db

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"hash"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// Oracle's tools need Java, which the test server's image lacks, so the
// tests write Oracle wallets themselves, laid out as orapki lays out
// auto-login ones (read from the image's own XDB wallet): a PKCS#12 whose
// one encrypted SafeContents holds the key and the certificates, behind
// a header that keeps its password.

const walletIterations = 5000

type algorithm struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue // under an explicit [0]: explicit0
}

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

type safeBag struct {
	ID         asn1.ObjectIdentifier
	Value      asn1.RawValue // under an explicit [0]: explicit0
	Attributes []attribute   `asn1:"set,optional"`
}

type certBag struct {
	ID   asn1.ObjectIdentifier
	Data []byte `asn1:"tag:0,explicit"`
}

func mustDER(t testing.TB, v any) []byte {
	t.Helper()
	b, err := asn1.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rawDER(der []byte) asn1.RawValue { return asn1.RawValue{FullBytes: der} }

// explicit0 is der under an explicit [0] tag, which encoding/asn1 does not
// add to a RawValue's FullBytes.
func explicit0(der []byte) asn1.RawValue {
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: der}
}

// oracleWallet returns an auto-login wallet, cwallet.sso's bytes: key and
// cert, when key is set, the certificate it logs in with; trusted, the
// certificates it trusts.
func oracleWallet(t testing.TB, key *rsa.PrivateKey, cert *x509.Certificate, trusted ...*x509.Certificate) []byte {
	t.Helper()
	// Oracle's are 7-bit bytes, which the MAC's key takes as BMP
	// characters and PBES2's as they are.
	password := make([]byte, 16)
	rand.Read(password)
	for i := range password {
		password[i] = 'a' + password[i]%26
	}
	localKeyID := []attribute{{Type: oidLocalKeyID, Values: []asn1.RawValue{rawDER(mustDER(t, []byte{1}))}}}
	var bags []safeBag
	if key != nil {
		pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		bags = append(bags,
			safeBag{ID: oidKeyBag, Value: explicit0(pkcs8), Attributes: localKeyID},
			safeBag{ID: oidCertBag, Value: explicit0(mustDER(t, certBag{ID: oidX509Certificate, Data: cert.Raw})), Attributes: localKeyID})
	}
	for _, c := range trusted {
		bags = append(bags, safeBag{ID: oidCertBag, Value: explicit0(mustDER(t, certBag{ID: oidX509Certificate, Data: c.Raw}))})
	}
	safeContents := mustDER(t, bags)

	salt, iv := make([]byte, 16), make([]byte, 16)
	rand.Read(salt)
	rand.Read(iv)
	aesKey, err := pbkdf2.Key(sha256.New, string(password), salt, walletIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(aesKey)
	pad := aes.BlockSize - len(safeContents)%aes.BlockSize
	plain := append(safeContents, bytes.Repeat([]byte{byte(pad)}, pad)...)
	encrypted := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, plain)
	kdf := mustDER(t, struct {
		Salt       []byte
		Iterations int
		PRF        algorithm
	}{salt, walletIterations, algorithm{Algorithm: oidHMACSHA256, Parameters: asn1.NullRawValue}})
	pbes2 := mustDER(t, struct{ KDF, Encryption algorithm }{
		algorithm{Algorithm: oidPBKDF2, Parameters: rawDER(kdf)},
		algorithm{Algorithm: oidAES256CBC, Parameters: rawDER(mustDER(t, iv))},
	})
	encryptedData := mustDER(t, struct {
		Version int
		Info    struct {
			ContentType asn1.ObjectIdentifier
			Algorithm   algorithm
			Content     []byte `asn1:"tag:0"`
		}
	}{Info: struct {
		ContentType asn1.ObjectIdentifier
		Algorithm   algorithm
		Content     []byte `asn1:"tag:0"`
	}{oidData, algorithm{Algorithm: oidPBES2, Parameters: rawDER(pbes2)}, encrypted}})
	authSafe := mustDER(t, []contentInfo{{ContentType: oidEncryptedData, Content: explicit0(encryptedData)}})

	macSalt := make([]byte, 8)
	rand.Read(macSalt)
	mac := hmac.New(sha1.New, pkcs12MACKey(password, macSalt, walletIterations))
	mac.Write(authSafe)
	pfx := mustDER(t, struct {
		Version  int
		AuthSafe contentInfo
		MAC      struct {
			Digest struct {
				Algorithm algorithm
				Digest    []byte
			}
			Salt       []byte
			Iterations int
		}
	}{
		Version:  3,
		AuthSafe: contentInfo{ContentType: oidData, Content: explicit0(mustDER(t, authSafe))},
		MAC: struct {
			Digest struct {
				Algorithm algorithm
				Digest    []byte
			}
			Salt       []byte
			Iterations int
		}{Digest: struct {
			Algorithm algorithm
			Digest    []byte
		}{algorithm{Algorithm: oidSHA1, Parameters: asn1.NullRawValue}, mac.Sum(nil)}, Salt: macSalt, Iterations: walletIterations},
	})

	headerKey := make([]byte, 16)
	rand.Read(headerKey)
	hb, _ := aes.NewCipher(headerKey)
	sealed := make([]byte, len(password))
	cipher.NewCBCEncrypter(hb, ssoIV).CryptBlocks(sealed, password)
	out := []byte{0xa1, 0xf8, 0x4e, 0x36, 0, 0, 0, 6}
	out = binary.BigEndian.AppendUint32(out, uint32(1+len(headerKey)+len(sealed)))
	out = append(out, 6)
	out = append(out, headerKey...)
	out = append(out, sealed...)
	return append(out, pfx...)
}

// pkcs12MACKey derives the key of a PKCS#12 MAC with SHA-1 (RFC 7292,
// appendix B.2).
func pkcs12MACKey(password, salt []byte, iterations int) []byte {
	const u, v = sha1.Size, 64
	bmp := make([]byte, 0, 2*len(password)+2)
	for _, b := range password {
		bmp = append(bmp, 0, b)
	}
	bmp = append(bmp, 0, 0)
	fill := func(s []byte) []byte {
		if len(s) == 0 {
			return nil
		}
		n := v * ((len(s) + v - 1) / v)
		out := make([]byte, n)
		for i := range out {
			out[i] = s[i%len(s)]
		}
		return out
	}
	d := bytes.Repeat([]byte{3}, v)
	in := append(fill(salt), fill(bmp)...)
	h := sha1.New()
	h.Write(d)
	h.Write(in)
	a := h.Sum(nil)
	for range iterations - 1 {
		sum := sha1.Sum(a)
		a = sum[:]
	}
	return a[:u]
}

// oracleTLSDir holds the test server's TLS: its CA, whose key signs the
// tests' client certificates, and the wallet its listener's TCPS takes
// (compose.yaml).
var oracleTLSDir = filepath.Join("testdata", "oracle-tls")

// oracleTestCA reads the test server's CA and its key.
func oracleTestCA(t testing.TB) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(oracleTLSDir, name))
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(b)
		if block == nil {
			t.Fatalf("%s holds no PEM", name)
		}
		return block.Bytes
	}
	cert, err := x509.ParseCertificate(read("ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.ParsePKCS1PrivateKey(read("ca-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// rsaCertificate makes an RSA key and its certificate, signed by parent,
// self-signed when parent is nil.
func rsaCertificate(t testing.TB, name string, usage x509.ExtKeyUsage, parent *x509.Certificate, parentKey *rsa.PrivateKey) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(100, 0, 0),
	}
	if parent == nil {
		tmpl.IsCA, tmpl.BasicConstraintsValid = true, true
		tmpl.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		parent, parentKey = tmpl, key
	} else {
		tmpl.DNSNames = []string{name}
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{usage}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// TestWriteOracleTLS writes the test server's CA and wallet again, for
// when they need replacing: DGOPHER_WRITE_ORACLE_TLS=1 go test
// ./internal/db -run TestWriteOracleTLS, then podman (or docker) compose
// --profile enterprise up -d --force-recreate --wait oracle.
func TestWriteOracleTLS(t *testing.T) {
	if os.Getenv("DGOPHER_WRITE_ORACLE_TLS") == "" {
		t.Skip("set DGOPHER_WRITE_ORACLE_TLS=1 to write the Oracle test server's CA and wallet")
	}
	ca, caKey := rsaCertificate(t, "DGopher test CA", 0, nil, nil)
	server, serverKey := rsaCertificate(t, "localhost", x509.ExtKeyUsageServerAuth, ca, caKey)
	write := func(name string, b []byte) {
		path := filepath.Join(oracleTLSDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		// Readable by the server's oracle user, whose id is not the
		// host's.
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}))
	write("ca-key.pem", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(caKey)}))
	write("server/cwallet.sso", oracleWallet(t, serverKey, server, ca))
}

var (
	oidSecretBag      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 5}
	oidLocalKeyID     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 21}
	oidSHA1           = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}
	oidTestSecretCred = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 16, 12, 12}
)

type testWalletSpec struct {
	version              byte // 0 => 54; 56 => autoLoginLocal
	headerType           byte // 0 => 6; 0x35 => DES hex
	cipherOID            asn1.ObjectIdentifier
	prfOID               asn1.ObjectIdentifier // nil => SHA256; empty non-nil => omitted (default SHA1)
	omitPRF              bool
	iterations           int // 0 => walletIterations unless useRawIter
	useRawIter           bool
	salt                 []byte // nil => 16 random bytes unless useRawSalt
	useRawSalt           bool
	iv                   []byte // nil => block-size random bytes unless useRawIV
	useRawIV             bool
	key                  crypto.PrivateKey
	cert                 *x509.Certificate
	trusted              []*x509.Certificate
	extraBags            []safeBag
	rawPlaintext         []byte
	rawCiphertext        []byte
	pfxVersion           int
	noEncryptedData      bool
	repeatEncryptedParts int
	localUser            string
}

func testPKCS12KDF(id byte, password, salt []byte, iterations, outLen int) []byte {
	const v = 64
	u16 := utf16.Encode([]rune(string(password)))
	bmp := make([]byte, 0, len(u16)*2+2)
	for _, r := range u16 {
		bmp = append(bmp, byte(r>>8), byte(r))
	}
	bmp = append(bmp, 0, 0)
	fill := func(s []byte) []byte {
		if len(s) == 0 {
			return nil
		}
		n := v * ((len(s) + v - 1) / v)
		out := make([]byte, n)
		for i := range out {
			out[i] = s[i%len(s)]
		}
		return out
	}
	d := bytes.Repeat([]byte{id}, v)
	iBuf := append(fill(salt), fill(bmp)...)
	var out []byte
	for len(out) < outLen {
		h := sha1.New()
		h.Write(d)
		h.Write(iBuf)
		a := h.Sum(nil)
		for range iterations - 1 {
			sum := sha1.Sum(a)
			a = sum[:]
		}
		out = append(out, a...)
		if len(out) >= outLen {
			break
		}
		b := fill(a)
		for off := 0; off < len(iBuf); off += v {
			carry := 1
			for j := v - 1; j >= 0; j-- {
				sum := int(iBuf[off+j]) + int(b[j]) + carry
				iBuf[off+j] = byte(sum)
				carry = sum >> 8
			}
		}
	}
	return out[:outLen]
}

func buildTestWallet(t testing.TB, spec testWalletSpec) []byte {
	t.Helper()
	ver := spec.version
	if ver == 0 {
		ver = 54
	}
	hdrType := spec.headerType
	if hdrType == 0 {
		hdrType = 6
	}
	cipherOID := spec.cipherOID
	if len(cipherOID) == 0 {
		cipherOID = oidAES256CBC
	}
	iter := spec.iterations
	if !spec.useRawIter && iter == 0 {
		iter = walletIterations
	}
	pfxVer := spec.pfxVersion
	if pfxVer == 0 {
		pfxVer = 3
	}

	rawPassword := make([]byte, 16)
	rand.Read(rawPassword)
	for i := range rawPassword {
		rawPassword[i] = 'a' + rawPassword[i]%26
	}
	p12Password := rawPassword
	if ver == 56 && hdrType == 6 {
		hostname, err := os.Hostname()
		if err != nil {
			t.Fatal(err)
		}
		if idx := strings.IndexByte(hostname, '.'); idx != -1 {
			hostname = hostname[:idx]
		}
		u := spec.localUser
		if u == "" {
			u = os.Getenv("USER")
		}
		mac := hmac.New(sha1.New, []byte(hostname+u))
		mac.Write(rawPassword)
		derived := mac.Sum(nil)
		for i, b := range derived {
			derived[i] = (b+128)%128%127 + 1
		}
		p12Password = derived[:16]
	}

	var safeContents []byte
	if spec.rawPlaintext != nil {
		safeContents = spec.rawPlaintext
	} else {
		localKeyID := []attribute{{Type: oidLocalKeyID, Values: []asn1.RawValue{rawDER(mustDER(t, []byte{1}))}}}
		var bags []safeBag
		if spec.key != nil {
			pkcs8, err := x509.MarshalPKCS8PrivateKey(spec.key)
			if err != nil {
				t.Fatal(err)
			}
			bags = append(bags,
				safeBag{ID: oidKeyBag, Value: explicit0(pkcs8), Attributes: localKeyID},
				safeBag{ID: oidCertBag, Value: explicit0(mustDER(t, certBag{ID: oidX509Certificate, Data: spec.cert.Raw})), Attributes: localKeyID})
		}
		for _, c := range spec.trusted {
			bags = append(bags, safeBag{ID: oidCertBag, Value: explicit0(mustDER(t, certBag{ID: oidX509Certificate, Data: c.Raw}))})
		}
		bags = append(bags, spec.extraBags...)
		safeContents = mustDER(t, bags)
	}

	salt := spec.salt
	if !spec.useRawSalt && salt == nil {
		salt = make([]byte, 16)
		rand.Read(salt)
	}

	var encAlgo algorithm
	var encrypted []byte
	switch {
	case cipherOID.Equal(oidPBEWithSHAAnd3KeyTripleDESCBC) || cipherOID.Equal(oidPBEWithSHAAnd40BitRC2CBC) || cipherOID.Equal(oidPBEWithSHAAnd128BitRC2CBC):
		pbeDER := mustDER(t, struct {
			Salt       []byte
			Iterations int
		}{salt, iter})
		encAlgo = algorithm{Algorithm: cipherOID, Parameters: rawDER(pbeDER)}
		if spec.rawCiphertext != nil {
			encrypted = spec.rawCiphertext
		} else if cipherOID.Equal(oidPBEWithSHAAnd3KeyTripleDESCBC) && iter >= 1 && len(salt) > 0 {
			key := testPKCS12KDF(1, p12Password, salt, iter, 24)
			iv := testPKCS12KDF(2, p12Password, salt, iter, 8)
			blk, err := des.NewTripleDESCipher(key)
			if err != nil {
				t.Fatal(err)
			}
			pad := des.BlockSize - len(safeContents)%des.BlockSize
			plain := append(append([]byte(nil), safeContents...), bytes.Repeat([]byte{byte(pad)}, pad)...)
			encrypted = make([]byte, len(plain))
			cipher.NewCBCEncrypter(blk, iv).CryptBlocks(encrypted, plain)
		} else {
			encrypted = bytes.Repeat([]byte{0x11}, 16)
		}
	default:
		keyLen := 32
		switch {
		case cipherOID.Equal(oidAES128CBC):
			keyLen = 16
		case cipherOID.Equal(oidAES192CBC):
			keyLen = 24
		}
		iv := spec.iv
		if !spec.useRawIV && iv == nil {
			iv = make([]byte, aes.BlockSize)
			rand.Read(iv)
		}
		var prfHash func() hash.Hash
		var kdfDER []byte
		if spec.omitPRF {
			prfHash = sha1.New
			kdfDER = mustDER(t, struct {
				Salt       []byte
				Iterations int
			}{salt, iter})
		} else {
			prfOID := spec.prfOID
			if len(prfOID) == 0 {
				prfOID = oidHMACSHA256
			}
			if prfOID.Equal(oidHMACSHA1) {
				prfHash = sha1.New
			} else {
				prfHash = sha256.New
			}
			kdfDER = mustDER(t, struct {
				Salt       []byte
				Iterations int
				PRF        algorithm
			}{salt, iter, algorithm{Algorithm: prfOID, Parameters: asn1.NullRawValue}})
		}
		pbes2DER := mustDER(t, struct{ KDF, Encryption algorithm }{
			algorithm{Algorithm: oidPBKDF2, Parameters: rawDER(kdfDER)},
			algorithm{Algorithm: cipherOID, Parameters: rawDER(mustDER(t, iv))},
		})
		encAlgo = algorithm{Algorithm: oidPBES2, Parameters: rawDER(pbes2DER)}
		if spec.rawCiphertext != nil {
			encrypted = spec.rawCiphertext
		} else if iter >= 1 && len(iv) == aes.BlockSize {
			aesKey, err := pbkdf2.Key(prfHash, string(p12Password), salt, iter, keyLen)
			if err != nil {
				t.Fatal(err)
			}
			blk, err := aes.NewCipher(aesKey)
			if err != nil {
				t.Fatal(err)
			}
			pad := aes.BlockSize - len(safeContents)%aes.BlockSize
			plain := append(append([]byte(nil), safeContents...), bytes.Repeat([]byte{byte(pad)}, pad)...)
			encrypted = make([]byte, len(plain))
			cipher.NewCBCEncrypter(blk, iv).CryptBlocks(encrypted, plain)
		} else {
			encrypted = bytes.Repeat([]byte{0x22}, 16)
		}
	}

	var authSafeItems []contentInfo
	if !spec.noEncryptedData {
		encryptedData := mustDER(t, struct {
			Version int
			Info    struct {
				ContentType asn1.ObjectIdentifier
				Algorithm   algorithm
				Content     []byte `asn1:"tag:0"`
			}
		}{Info: struct {
			ContentType asn1.ObjectIdentifier
			Algorithm   algorithm
			Content     []byte `asn1:"tag:0"`
		}{oidData, encAlgo, encrypted}})
		n := max(1, spec.repeatEncryptedParts)
		for range n {
			authSafeItems = append(authSafeItems, contentInfo{ContentType: oidEncryptedData, Content: explicit0(encryptedData)})
		}
	}
	authSafe := mustDER(t, authSafeItems)
	pfx := mustDER(t, struct {
		Version  int
		AuthSafe contentInfo
	}{
		Version:  pfxVer,
		AuthSafe: contentInfo{ContentType: oidData, Content: explicit0(mustDER(t, authSafe))},
	})

	switch hdrType {
	case 6:
		headerKey := make([]byte, 16)
		rand.Read(headerKey)
		hb, _ := aes.NewCipher(headerKey)
		sealed := make([]byte, len(rawPassword))
		cipher.NewCBCEncrypter(hb, ssoIV).CryptBlocks(sealed, rawPassword)
		out := []byte{0xa1, 0xf8, 0x4e, ver, 0, 0, 0, 6}
		out = binary.BigEndian.AppendUint32(out, uint32(1+len(headerKey)+len(sealed)))
		out = append(out, 6)
		out = append(out, headerKey...)
		out = append(out, sealed...)
		return append(out, pfx...)
	case 0x35:
		desKey := []byte("01234567")
		blk, err := des.NewCipher(desKey)
		if err != nil {
			t.Fatal(err)
		}
		// 16-byte password + 8 bytes PKCS#5 padding = 24 bytes (0x30 hex chars).
		padded := append(append([]byte(nil), rawPassword...), bytes.Repeat([]byte{8}, 8)...)
		sealed := make([]byte, len(padded))
		cipher.NewCBCEncrypter(blk, make([]byte, des.BlockSize)).CryptBlocks(sealed, padded)
		out := []byte{0xa1, 0xf8, 0x4e, ver, 0, 0, 0, 6}
		out = binary.BigEndian.AppendUint32(out, 0)
		out = append(out, 0x35)
		out = append(out, []byte(hex.EncodeToString(desKey))...)
		out = append(out, []byte(hex.EncodeToString(sealed))...)
		return append(out, pfx...)
	default:
		t.Fatalf("unsupported test headerType %d", hdrType)
		return nil
	}
}

func ecdsaCertificate(t testing.TB, name string, parent *x509.Certificate, parentKey crypto.Signer) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(100, 0, 0),
		DNSNames:     []string{name},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}
