// Package artifact exports the current domain certificate locally and to remote storage.
package artifact

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"golang.org/x/sys/unix"

	"acmux/internal/server/config"
)

// Pair contains one matched certificate and key from SQLite.
type Pair struct {
	Name, CA, Chain, Key string
}

// Local exchanges directories on the same filesystem so both files switch together.
func (p Pair) Local(root string) error {
	if !config.ValidName(p.CA) || !config.ValidName(p.Name) {
		return errors.New("invalid output name")
	}
	parent := filepath.Join(root, p.CA)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".export-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.WriteFile(filepath.Join(stage, "fullchain.pem"), []byte(p.Chain), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "private.key"), []byte(p.Key), 0600); err != nil {
		return err
	}
	dst := filepath.Join(parent, p.Name)
	if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dst, unix.RENAME_EXCHANGE); errors.Is(err, os.ErrNotExist) {
		return os.Rename(stage, dst)
	} else {
		return err
	}
}

// RemoveLocal removes only the certificate chain and private key for one issuer.
func RemoveLocal(root, ca, name string) error {
	if !config.ValidName(ca) || !config.ValidName(name) {
		return errors.New("invalid output name")
	}
	directory := filepath.Join(root, ca, name)
	var result error
	for _, filename := range []string{"fullchain.pem", "private.key"} {
		if err := os.Remove(filepath.Join(directory, filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (p Pair) archive() ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range []struct{ name, data string }{{"fullchain.pem", p.Chain}, {"private.key", p.Key}} {
		if err := tw.WriteHeader(&tar.Header{Name: p.Name + "/" + f.name, Mode: 0600, Size: int64(len(f.data)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write([]byte(f.data)); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Encrypt produces a single in-memory ciphertext shared by all destinations.
func (p Pair) Encrypt(cfg *config.Config) ([]byte, error) {
	data, archiveErr := p.archive()
	if archiveErr != nil {
		return nil, archiveErr
	}
	if cfg.Archive.Encryption == "age" {
		recipient, err := age.NewScryptRecipient(cfg.Archive.Password)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		writer, err := age.Encrypt(&buf, recipient)
		if err != nil {
			return nil, err
		}
		if _, err := writer.Write(data); err != nil {
			return nil, err
		}
		if err := writer.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	material, err := pbkdf2.Key(sha256.New, cfg.Archive.Password, salt, 10000, 32+aes.BlockSize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(material[:32])
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(data)%aes.BlockSize
	data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, material[32:]).CryptBlocks(data, data)
	return append(append([]byte("Salted__"), salt...), data...), nil
}

// Storage holds the connection settings for one publication destination.
type Storage struct {
	Endpoint        string
	Region          string
	Bucket          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	ForcePathStyle  bool
}

// Upload sends one encrypted archive without additional SDK retries.
func Upload(ctx context.Context, target Storage, ca, name, format string, data []byte) error {
	key := ca + "/" + name + ".tar.enc"
	if format == "age" {
		key = ca + "/" + name + ".tar.age"
	}
	return target.put(ctx, target.objectKey(key), data)
}

// TestWrite writes a fixed probe object and returns its key.
func TestWrite(ctx context.Context, target Storage) (string, error) {
	key := target.objectKey(".acmux/write-test")
	if err := target.put(ctx, key, []byte("ACMUX storage write test\n")); err != nil {
		return "", err
	}
	return key, nil
}

func (target Storage) objectKey(key string) string {
	if prefix := strings.Trim(target.Prefix, "/"); prefix != "" {
		return prefix + "/" + key
	}
	return key
}

func (target Storage) options() s3.Options {
	opts := s3.Options{Region: target.Region, UsePathStyle: target.ForcePathStyle, RetryMaxAttempts: 1,
		Credentials: credentials.NewStaticCredentialsProvider(target.AccessKeyID, target.SecretAccessKey, "")}
	if target.Endpoint != "" {
		opts.BaseEndpoint = aws.String(target.Endpoint)
	}
	return opts
}

func (target Storage) put(ctx context.Context, key string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err := s3.New(target.options()).PutObject(ctx, &s3.PutObjectInput{Bucket: &target.Bucket, Key: &key, Body: bytes.NewReader(data)})
	return err
}
