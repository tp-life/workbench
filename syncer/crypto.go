package syncer

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
	"golang.org/x/crypto/pbkdf2"
)

const (
	ProtocolVersion    = 1
	DefaultPBKDF2Iters = 600_000
	verifierPlaintext  = "dashbord-sync-verifier-v1"
	aadPrefix          = "dashbord-sync:v1:"
)

// NamespaceUUID is the fixed UUIDv5 namespace for deterministic sync IDs.
var NamespaceUUID = store.SyncNamespaceUUID

// DeterministicUUID5 returns a stable UUIDv5 derived from parts.
func DeterministicUUID5(parts ...string) string {
	return store.SyncDeterministicUUID5(parts...)
}

// MetaFile is stored at <prefix>/meta.json to verify bucket passphrase & key epoch before any writes.
type MetaFile struct {
	Version     int       `json:"version"`
	KeyEpoch    int       `json:"key_epoch"`
	KDF         string    `json:"kdf"`
	Iterations  int       `json:"iterations"`
	SaltB64     string    `json:"salt"`
	VerifierB64 string    `json:"verifier"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ErrInvalidPassphrase is returned when a passphrase fails to decrypt meta.json's verifier.
var ErrInvalidPassphrase = errors.New("同步口令错误，无法解密云端校验头")

// ErrKeyEpochMismatch is returned when another device rotated the bucket passphrase.
var ErrKeyEpochMismatch = errors.New("云端同步口令已轮换，请重新输入新口令")

// DeriveKey derives a 32-byte AES-256 key from passphrase using PBKDF2-SHA256.
func DeriveKey(passphrase string, salt []byte, iterations int) []byte {
	if iterations <= 0 {
		iterations = DefaultPBKDF2Iters
	}
	return pbkdf2.Key([]byte(passphrase), salt, iterations, 32, sha256.New)
}

// NewMetaFile creates a fresh meta.json and returns both the metadata and derived 32-byte key.
func NewMetaFile(passphrase string, keyEpoch, iterations int) (MetaFile, []byte, error) {
	if len(passphrase) < 6 {
		return MetaFile{}, nil, errors.New("同步口令长度不能少于 6 位")
	}
	if keyEpoch <= 0 {
		keyEpoch = 1
	}
	if iterations <= 0 {
		iterations = DefaultPBKDF2Iters
	}
	salt := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return MetaFile{}, nil, err
	}
	key := DeriveKey(passphrase, salt, iterations)
	ver, err := sealRaw(key, "meta.json", []byte(verifierPlaintext))
	if err != nil {
		return MetaFile{}, nil, err
	}
	now := time.Now().UTC()
	return MetaFile{
		Version:     ProtocolVersion,
		KeyEpoch:    keyEpoch,
		KDF:         "pbkdf2-sha256",
		Iterations:  iterations,
		SaltB64:     base64.StdEncoding.EncodeToString(salt),
		VerifierB64: base64.StdEncoding.EncodeToString(ver),
		CreatedAt:   now,
		UpdatedAt:   now,
	}, key, nil
}

// VerifyMeta derives the key from passphrase using meta's KDF params and verifies the verifier block.
func VerifyMeta(meta MetaFile, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, ErrInvalidPassphrase
	}
	salt, err := base64.StdEncoding.DecodeString(meta.SaltB64)
	if err != nil || len(salt) < 16 {
		return nil, errors.New("云端 meta.json 损坏（无效 salt）")
	}
	ver, err := base64.StdEncoding.DecodeString(meta.VerifierB64)
	if err != nil {
		return nil, errors.New("云端 meta.json 损坏（无效 verifier）")
	}
	key := DeriveKey(passphrase, salt, meta.Iterations)
	plain, err := openRaw(key, "meta.json", ver)
	if err != nil || string(plain) != verifierPlaintext {
		return nil, ErrInvalidPassphrase
	}
	return key, nil
}

func sealRaw(key []byte, objectKey string, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	aad := []byte(aadPrefix + objectKey)
	return gcm.Seal(nonce, nonce, plain, aad), nil
}

func openRaw(key []byte, objectKey string, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(ciphertext) < ns+gcm.Overhead() {
		return nil, errors.New("密文数据过短或已损坏")
	}
	aad := []byte(aadPrefix + objectKey)
	return gcm.Open(nil, ciphertext[:ns], ciphertext[ns:], aad)
}

// Seal compresses plain with gzip and encrypts with AES-256-GCM bound to objectKey via AAD.
func Seal(key []byte, objectKey string, plain []byte) ([]byte, error) {
	var gzBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gw.Write(plain); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return sealRaw(key, objectKey, gzBuf.Bytes())
}

// Open decrypts AES-256-GCM (verifying AAD == objectKey) and gunzips the payload.
func Open(key []byte, objectKey string, ciphertext []byte) ([]byte, error) {
	gzBytes, err := openRaw(key, objectKey, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("解密失败: %w", err)
	}
	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, fmt.Errorf("解压失败: %w", err)
	}
	defer gr.Close()
	return io.ReadAll(gr)
}

// CanonicalHash computes a deterministic SHA-256 hex digest of any JSON-serializable value.
func CanonicalHash(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "", err
	}
	norm, err := json.Marshal(generic)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(norm)
	return hex.EncodeToString(sum[:]), nil
}
