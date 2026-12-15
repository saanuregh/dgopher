package db

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/user"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	maxWalletBytes          = 4 << 20
	maxWalletPasswordLen    = 4096
	maxWalletIterations     = 1_000_000
	maxWalletSaltLen        = 1024
	maxWalletDERPad         = 64
	maxWalletBags           = 1024
	maxWalletEncryptedParts = 64
)

var (
	oidData                          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidEncryptedData                 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 6}
	oidKeyBag                        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 1}
	oidCertBag                       = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}
	oidX509Certificate               = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 22, 1}
	oidPBES2                         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2                        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACSHA1                      = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}
	oidHMACSHA256                    = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidAES128CBC                     = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}
	oidAES192CBC                     = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}
	oidAES256CBC                     = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidPBEWithSHAAnd3KeyTripleDESCBC = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 3}
	oidPBEWithSHAAnd128BitRC2CBC     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 5}
	oidPBEWithSHAAnd40BitRC2CBC      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 6}
)

var (
	ssoMagic = []byte{0xa1, 0xf8, 0x4e}
	// ssoIV is the fixed IV of the auto-login header's encrypted password.
	ssoIV = []byte{192, 52, 216, 49, 28, 2, 206, 248, 81, 240, 20, 75, 129, 237, 75, 242}
)

// oracleWalletCerts holds the X.509 certificates and private keys extracted
// from an Oracle auto-login wallet (cwallet.sso).
type oracleWalletCerts struct {
	Certificates []*x509.Certificate
	PrivateKeys  []crypto.PrivateKey
}

type walletAlgoID struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type walletContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"tag:0,explicit,optional"`
}

type walletPFX struct {
	Version  int
	AuthSafe walletContentInfo
	MacData  asn1.RawValue `asn1:"optional"`
}

type walletEncryptedContentInfo struct {
	ContentType                asn1.ObjectIdentifier
	ContentEncryptionAlgorithm walletAlgoID
	EncryptedContent           []byte `asn1:"tag:0,optional"`
}

type walletEncryptedData struct {
	Version              int
	EncryptedContentInfo walletEncryptedContentInfo
}

type walletSafeBag struct {
	ID    asn1.ObjectIdentifier
	Value asn1.RawValue
}

type walletCertBag struct {
	ID   asn1.ObjectIdentifier
	Data []byte `asn1:"tag:0,explicit"`
}

// readOracleWallet reads and parses an Oracle auto-login wallet file
// (cwallet.sso) with strict size and structure bounds.
func readOracleWallet(path string) (*oracleWalletCerts, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("wallet is not a regular file")
	}
	if info.Size() > maxWalletBytes {
		return nil, fmt.Errorf("wallet exceeds %d bytes", maxWalletBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxWalletBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxWalletBytes {
		return nil, fmt.Errorf("wallet exceeds %d bytes", maxWalletBytes)
	}
	return parseOracleWallet(data)
}

// parseOracleWallet parses the bytes of an Oracle auto-login wallet
// (cwallet.sso) and returns only its X.509 certificates and private keys.
func parseOracleWallet(data []byte) (*oracleWalletCerts, error) {
	if len(data) < 13 {
		return nil, errors.New("wallet data too small")
	}
	if !bytes.Equal(data[:3], ssoMagic) {
		return nil, errors.New("invalid Oracle wallet magic")
	}

	var autoLoginLocal bool
	switch data[3] {
	case 54, 55:
	case 56:
		autoLoginLocal = true
	default:
		return nil, fmt.Errorf("unsupported Oracle wallet version %d", data[3])
	}

	headerVersion := binary.BigEndian.Uint32(data[4:8])
	if headerVersion != 6 {
		return nil, fmt.Errorf("unsupported Oracle wallet header version %d", headerVersion)
	}
	size := binary.BigEndian.Uint32(data[8:12])
	num3 := data[12]

	var password, pfx []byte
	switch num3 {
	case 5:
		password = nil
		pfx = data[12:]
	case 6:
		if size < 17 {
			return nil, errors.New("invalid Oracle wallet header size")
		}
		passwordLen := uint64(size) - 17
		if passwordLen == 0 || passwordLen > maxWalletPasswordLen || passwordLen%aes.BlockSize != 0 {
			return nil, fmt.Errorf("invalid Oracle wallet password length %d", passwordLen)
		}
		if 13+16+passwordLen > uint64(len(data)) {
			return nil, errors.New("truncated Oracle wallet header")
		}
		blk, err := aes.NewCipher(data[13:29])
		if err != nil {
			return nil, err
		}
		password = decryptCBC(blk, ssoIV, data[29:29+passwordLen])
		if autoLoginLocal {
			password, err = deriveLocalWalletPassword(password)
			if err != nil {
				return nil, err
			}
		}
		pfx = data[29+passwordLen:]
	case 0x35:
		if len(data)-13 < 16+0x30 {
			return nil, errors.New("truncated Oracle wallet DES header")
		}
		rgbKey, err := hex.DecodeString(string(data[13:29]))
		if err != nil || len(rgbKey) != des.BlockSize {
			return nil, errors.New("invalid Oracle wallet DES key")
		}
		ct, err := hex.DecodeString(string(data[29 : 29+0x30]))
		if err != nil || len(ct) == 0 || len(ct)%des.BlockSize != 0 {
			return nil, errors.New("invalid Oracle wallet DES password")
		}
		blk, err := des.NewCipher(rgbKey)
		if err != nil {
			return nil, err
		}
		password = unpadPKCS7Tolerant(decryptCBC(blk, make([]byte, des.BlockSize), ct), blk.BlockSize())
		pfx = data[29+0x30:]
	default:
		return nil, fmt.Errorf("unsupported Oracle wallet header type %d", num3)
	}

	certs, err := parseOracleWalletPFX(pfx, password)
	if err != nil && autoLoginLocal {
		return nil, fmt.Errorf("reading local auto-login wallet: %w", err)
	}
	return certs, err
}

func deriveLocalWalletPassword(password []byte) ([]byte, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, fmt.Errorf("reading hostname for local auto-login wallet: %w", err)
	}
	if idx := strings.IndexByte(hostname, '.'); idx != -1 {
		hostname = hostname[:idx]
	}
	userName := os.Getenv("USER")
	if userName == "" {
		u, err := user.Current()
		if err != nil {
			return nil, fmt.Errorf("reading current user for local auto-login wallet: %w", err)
		}
		if u == nil {
			return nil, errors.New("current user unavailable for local auto-login wallet")
		}
		userName = u.Name
	}
	mac := hmac.New(sha1.New, []byte(hostname+userName))
	mac.Write(password)
	derived := mac.Sum(nil)
	for i, b := range derived {
		derived[i] = (b+128)%128%127 + 1
	}
	return derived[:16], nil
}

func parseOracleWalletPFX(pfxData, password []byte) (*oracleWalletCerts, error) {
	var pfx walletPFX
	if _, err := asn1.Unmarshal(pfxData, &pfx); err != nil {
		return nil, fmt.Errorf("parsing PKCS#12 PFX: %w", err)
	}
	if pfx.Version < 2 {
		return nil, fmt.Errorf("unsupported PKCS#12 version %d", pfx.Version)
	}
	if !pfx.AuthSafe.ContentType.Equal(oidData) {
		return nil, fmt.Errorf("unexpected PKCS#12 AuthSafe content type %s", pfx.AuthSafe.ContentType)
	}
	var authSafeBytes []byte
	if _, err := asn1.Unmarshal(pfx.AuthSafe.Content.Bytes, &authSafeBytes); err != nil {
		return nil, fmt.Errorf("parsing PKCS#12 AuthSafe data: %w", err)
	}
	var authenticatedSafe []walletContentInfo
	if _, err := asn1.Unmarshal(authSafeBytes, &authenticatedSafe); err != nil {
		return nil, fmt.Errorf("parsing PKCS#12 AuthenticatedSafe: %w", err)
	}

	out := &oracleWalletCerts{}
	encryptedCount := 0
	totalBags := 0
	iterBudget := 2 * maxWalletIterations
	for _, item := range authenticatedSafe {
		if !item.ContentType.Equal(oidEncryptedData) {
			continue
		}
		encryptedCount++
		if encryptedCount > maxWalletEncryptedParts {
			return nil, fmt.Errorf("PKCS#12 wallet exceeds %d encrypted sections", maxWalletEncryptedParts)
		}
		var ed walletEncryptedData
		if _, err := asn1.Unmarshal(item.Content.Bytes, &ed); err != nil {
			return nil, fmt.Errorf("parsing PKCS#12 EncryptedData: %w", err)
		}
		if !ed.EncryptedContentInfo.ContentType.Equal(oidData) {
			return nil, fmt.Errorf("unexpected PKCS#12 EncryptedContentInfo type %s", ed.EncryptedContentInfo.ContentType)
		}
		plain, err := decryptWalletContent(ed.EncryptedContentInfo, password, &iterBudget)
		if err != nil {
			return nil, err
		}
		if err := parseWalletSafeContents(plain, out, &totalBags); err != nil {
			return nil, err
		}
	}
	if encryptedCount == 0 {
		return nil, errors.New("PKCS#12 wallet contains no encrypted data")
	}
	return out, nil
}

func decryptWalletContent(eci walletEncryptedContentInfo, password []byte, iterBudget *int) ([]byte, error) {
	if len(eci.EncryptedContent) == 0 {
		return nil, errors.New("empty wallet ciphertext")
	}
	alg := eci.ContentEncryptionAlgorithm
	var (
		blk cipher.Block
		iv  []byte
		err error
	)
	switch {
	case alg.Algorithm.Equal(oidPBEWithSHAAnd40BitRC2CBC), alg.Algorithm.Equal(oidPBEWithSHAAnd128BitRC2CBC):
		return nil, errors.New("RC2 wallet decryption is not supported")
	case alg.Algorithm.Equal(oidPBES2):
		blk, iv, err = newWalletPBES2Cipher(alg.Parameters.FullBytes, password, iterBudget)
	case alg.Algorithm.Equal(oidPBEWithSHAAnd3KeyTripleDESCBC):
		blk, iv, err = newWallet3DESCipher(alg.Parameters.FullBytes, password, iterBudget)
	default:
		return nil, fmt.Errorf("unsupported wallet encryption algorithm %s", alg.Algorithm)
	}
	if err != nil {
		return nil, err
	}

	ct := eci.EncryptedContent
	blockSize := blk.BlockSize()
	if len(iv) != blockSize {
		return nil, fmt.Errorf("invalid wallet IV length %d (want %d)", len(iv), blockSize)
	}
	if len(ct)%blockSize != 0 {
		return nil, fmt.Errorf("invalid wallet ciphertext length %d", len(ct))
	}
	return unpadPKCS7Tolerant(decryptCBC(blk, iv, ct), blockSize), nil
}

func decryptCBC(blk cipher.Block, iv, ct []byte) []byte {
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(plain, ct)
	return plain
}

func isOctetString(v asn1.RawValue) bool {
	return v.Class == asn1.ClassUniversal && v.Tag == asn1.TagOctetString && !v.IsCompound
}

func isExplicitTag0(v asn1.RawValue) bool {
	return v.Class == asn1.ClassContextSpecific && v.Tag == 0
}

func newWalletPBES2Cipher(paramDER, password []byte, iterBudget *int) (cipher.Block, []byte, error) {
	var params struct {
		Kdf              walletAlgoID
		EncryptionScheme walletAlgoID
	}
	if _, err := asn1.Unmarshal(paramDER, &params); err != nil {
		return nil, nil, fmt.Errorf("parsing PBES2 parameters: %w", err)
	}
	if !params.Kdf.Algorithm.Equal(oidPBKDF2) {
		return nil, nil, fmt.Errorf("unsupported PBES2 KDF %s", params.Kdf.Algorithm)
	}

	var kdfParams struct {
		Salt       asn1.RawValue
		Iterations int
		KeyLength  int          `asn1:"optional"`
		Prf        walletAlgoID `asn1:"optional"`
	}
	if _, err := asn1.Unmarshal(params.Kdf.Parameters.FullBytes, &kdfParams); err != nil {
		return nil, nil, fmt.Errorf("parsing PBKDF2 parameters: %w", err)
	}
	if !isOctetString(kdfParams.Salt) {
		return nil, nil, errors.New("PBKDF2 salt must be an octet string")
	}
	if len(kdfParams.Salt.Bytes) > maxWalletSaltLen {
		return nil, nil, fmt.Errorf("PBKDF2 salt length %d exceeds limit", len(kdfParams.Salt.Bytes))
	}
	if kdfParams.Iterations < 1 || kdfParams.Iterations > maxWalletIterations || kdfParams.Iterations > *iterBudget {
		return nil, nil, fmt.Errorf("PBKDF2 iteration count %d out of bounds", kdfParams.Iterations)
	}
	*iterBudget -= kdfParams.Iterations

	var prf func() hash.Hash
	switch {
	case kdfParams.Prf.Algorithm.Equal(oidHMACSHA256):
		prf = sha256.New
	case kdfParams.Prf.Algorithm.Equal(oidHMACSHA1), len(kdfParams.Prf.Algorithm) == 0:
		prf = sha1.New
	default:
		return nil, nil, fmt.Errorf("unsupported PBES2 PRF %s", kdfParams.Prf.Algorithm)
	}

	var keyLen int
	switch {
	case params.EncryptionScheme.Algorithm.Equal(oidAES128CBC):
		keyLen = 16
	case params.EncryptionScheme.Algorithm.Equal(oidAES192CBC):
		keyLen = 24
	case params.EncryptionScheme.Algorithm.Equal(oidAES256CBC):
		keyLen = 32
	default:
		return nil, nil, fmt.Errorf("unsupported PBES2 cipher %s", params.EncryptionScheme.Algorithm)
	}
	if kdfParams.KeyLength != 0 && kdfParams.KeyLength != keyLen {
		return nil, nil, fmt.Errorf("PBKDF2 key length %d does not match cipher key length %d", kdfParams.KeyLength, keyLen)
	}

	ivParam := params.EncryptionScheme.Parameters
	if !isOctetString(ivParam) {
		return nil, nil, errors.New("PBES2 IV must be an octet string")
	}
	if len(ivParam.Bytes) != aes.BlockSize {
		return nil, nil, fmt.Errorf("invalid AES-CBC IV length %d", len(ivParam.Bytes))
	}

	key, err := pbkdf2.Key(prf, string(password), kdfParams.Salt.Bytes, kdfParams.Iterations, keyLen)
	if err != nil {
		return nil, nil, err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	return blk, ivParam.Bytes, nil
}

func newWallet3DESCipher(paramDER, password []byte, iterBudget *int) (cipher.Block, []byte, error) {
	var params struct {
		Salt       []byte
		Iterations int
	}
	if _, err := asn1.Unmarshal(paramDER, &params); err != nil {
		return nil, nil, fmt.Errorf("parsing 3DES PBE parameters: %w", err)
	}
	if len(params.Salt) == 0 || len(params.Salt) > maxWalletSaltLen {
		return nil, nil, fmt.Errorf("3DES PBE salt length %d out of bounds", len(params.Salt))
	}
	// PKCS#12 3DES derivation runs 3 SHA-1 iteration loops (2 for 24-byte key, 1 for 8-byte IV).
	if params.Iterations < 1 || params.Iterations > maxWalletIterations || params.Iterations > *iterBudget/3 {
		return nil, nil, fmt.Errorf("3DES PBE iteration count %d out of bounds", params.Iterations)
	}
	*iterBudget -= 3 * params.Iterations
	key := pkcs12DeriveSHA1(1, password, params.Salt, params.Iterations, 24)
	iv := pkcs12DeriveSHA1(2, password, params.Salt, params.Iterations, des.BlockSize)
	blk, err := des.NewTripleDESCipher(key)
	if err != nil {
		return nil, nil, err
	}
	return blk, iv, nil
}

// pkcs12DeriveSHA1 derives key or IV material using PKCS#12 (RFC 7292 Appendix
// B.2) with SHA-1.
func pkcs12DeriveSHA1(id byte, password, salt []byte, iterations, outLen int) []byte {
	const v = 64
	u16 := utf16.Encode([]rune(string(password)))
	bmp := make([]byte, len(u16)*2+2)
	for i, r := range u16 {
		binary.BigEndian.PutUint16(bmp[i*2:], r)
	}

	fill := func(in []byte) []byte {
		if len(in) == 0 {
			return nil
		}
		n := v * ((len(in) + v - 1) / v)
		out := make([]byte, n)
		for i := range out {
			out[i] = in[i%len(in)]
		}
		return out
	}

	d := bytes.Repeat([]byte{id}, v)
	iBuf := append(fill(salt), fill(bmp)...)
	out := make([]byte, 0, outLen+sha1.Size)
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

// unpadPKCS7Tolerant strips valid PKCS#7 padding when present and leaves out
// unchanged otherwise, matching Oracle wallet compatibility without panicking
// on malformed trailing bytes.
func unpadPKCS7Tolerant(out []byte, blockSize int) []byte {
	if len(out) == 0 {
		return out
	}
	pad := int(out[len(out)-1])
	if pad < 1 || pad > blockSize || pad > len(out) {
		return out
	}
	for _, b := range out[len(out)-pad:] {
		if b != byte(pad) {
			return out
		}
	}
	return out[:len(out)-pad]
}

func parseWalletSafeContents(plain []byte, out *oracleWalletCerts, totalBags *int) error {
	// Compatibility with Oracle wallets where trailing zero bytes of a 2-byte
	// DER length SEQUENCE were stripped as padding.
	if len(plain) >= 4 && plain[0] == 0x30 && plain[1] == 0x82 {
		wantLen := int(binary.BigEndian.Uint16(plain[2:4])) + 4
		if len(plain) < wantLen {
			deficit := wantLen - len(plain)
			if deficit > maxWalletDERPad {
				return fmt.Errorf("wallet SafeContents truncated by %d bytes", deficit)
			}
			plain = append(plain, make([]byte, deficit)...)
		}
	}

	var bags []walletSafeBag
	if _, err := asn1.Unmarshal(plain, &bags); err != nil {
		return fmt.Errorf("parsing wallet SafeContents: %w", err)
	}
	if *totalBags+len(bags) > maxWalletBags {
		return fmt.Errorf("wallet exceeds %d bags", maxWalletBags)
	}
	*totalBags += len(bags)

	for _, bag := range bags {
		switch {
		case bag.ID.Equal(oidCertBag):
			if !isExplicitTag0(bag.Value) {
				return errors.New("invalid wallet certBag value")
			}
			var cb walletCertBag
			if _, err := asn1.Unmarshal(bag.Value.Bytes, &cb); err != nil {
				return fmt.Errorf("parsing wallet certBag: %w", err)
			}
			if !cb.ID.Equal(oidX509Certificate) {
				continue
			}
			cert, err := x509.ParseCertificate(cb.Data)
			if err != nil {
				return fmt.Errorf("parsing wallet certificate: %w", err)
			}
			if !slices.ContainsFunc(out.Certificates, func(c *x509.Certificate) bool { return bytes.Equal(c.Raw, cert.Raw) }) {
				out.Certificates = append(out.Certificates, cert)
			}

		case bag.ID.Equal(oidKeyBag):
			if !isExplicitTag0(bag.Value) {
				return errors.New("invalid wallet keyBag value")
			}
			key, err := parseWalletPrivateKey(bag.Value.Bytes)
			if err != nil {
				return err
			}
			out.PrivateKeys = append(out.PrivateKeys, key)
			// Ignore other bags (including secretBag); DGopher only extracts TLS certs and keys.
		}
	}
	return nil
}

func parseWalletPrivateKey(der []byte) (crypto.PrivateKey, error) {
	if key, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		return key, nil
	}
	var pki struct {
		Version        int
		Algorithm      walletAlgoID
		PrivateKeyData []byte
	}
	if _, err := asn1.Unmarshal(der, &pki); err != nil {
		return nil, fmt.Errorf("parsing wallet private key: %w", err)
	}
	key, err := x509.ParsePKCS1PrivateKey(pki.PrivateKeyData)
	if err != nil {
		return nil, fmt.Errorf("parsing wallet private key: %w", err)
	}
	return key, nil
}
