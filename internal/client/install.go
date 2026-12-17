package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"

	"acmux/internal/protocol"
)

const chainFile = "fullchain.pem"
const keyFile = "private.key"

func write(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c certificate) matches(leaf *x509.Certificate) bool {
	if protocol.KeyType(leaf.PublicKey) != c.KeyType || len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.URIs) != 0 {
		return false
	}
	var addresses []netip.Addr
	for _, ip := range leaf.IPAddresses {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return false
		}
		addresses = append(addresses, addr.Unmap())
	}
	slices.SortFunc(addresses, netip.Addr.Compare)
	return slices.Equal(slices.Compact(addresses), c.IPs)
}

func (c certificate) verify(dir string) (*x509.Certificate, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, chainFile), filepath.Join(dir, keyFile))
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	if !c.matches(leaf) {
		return nil, errors.New("certificate addresses or key type differ")
	}
	pool := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, err
		}
		pool.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Intermediates: pool}); err != nil {
		return nil, err
	}
	return leaf, nil
}

func (s *session) hook(ctx context.Context, name, dir string, expiry int64) error {
	for _, argv := range s.Hooks[name] {
		limit, cancel := context.WithTimeout(ctx, s.cfg.HookTimeout)
		cmd := exec.CommandContext(limit, argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "ACME_CERT_NAME="+s.Name, "ACME_CERT_DIR="+s.Dir)
		if dir != "" {
			cmd.Env = append(cmd.Env, "ACME_FULLCHAIN_FILE="+filepath.Join(dir, chainFile), "ACME_KEY_FILE="+filepath.Join(dir, keyFile), "ACME_NOT_AFTER="+strconv.FormatInt(expiry, 10))
		}
		if name == "on_failure" {
			cmd.Env = append(cmd.Env, "ACME_ERROR="+s.failure)
		}
		err := cmd.Run()
		cancel()
		if err != nil {
			return fmt.Errorf("%s failed", name)
		}
	}
	return nil
}

func (s *session) rollback(ctx context.Context) error {
	for _, file := range []string{chainFile, keyFile} {
		dst := filepath.Join(s.Dir, file)
		if !s.state.Previous[file] {
			if err := remove(dst); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.pending, "old-"+file))
		if err != nil {
			return err
		}
		if err := write(dst, data, 0600); err != nil {
			return err
		}
	}
	s.state.Previous = nil
	if err := s.save(); err != nil {
		return err
	}
	if old, err := installed(s.Dir); err == nil {
		return s.hook(ctx, "post_install", s.Dir, old.NotAfter.Unix())
	}
	return nil
}

func (s *session) install(ctx context.Context) error {
	leaf, err := s.verify(s.pending)
	if err != nil {
		return err
	}
	expiry := leaf.NotAfter.Unix()
	if err := s.hook(ctx, "pre_install", s.pending, expiry); err != nil {
		return err
	}
	previous := map[string]bool{}
	for _, file := range []string{chainFile, keyFile} {
		data, err := os.ReadFile(filepath.Join(s.Dir, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := write(filepath.Join(s.pending, "old-"+file), data, 0600); err != nil {
			return err
		}
		previous[file] = true
	}
	s.state.Previous = previous
	if err := s.save(); err != nil {
		return err
	}
	for _, file := range []string{chainFile, keyFile} {
		var data []byte
		data, err = os.ReadFile(filepath.Join(s.pending, file))
		if err == nil {
			err = write(filepath.Join(s.Dir, file), data, 0600)
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = s.hook(ctx, "post_install", s.Dir, expiry)
	}
	if err != nil {
		return errors.Join(err, s.rollback(context.WithoutCancel(ctx)))
	}
	s.state.Committed = true
	if err := s.save(); err != nil {
		return err
	}
	return os.RemoveAll(s.pending)
}
