package client

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"acmux/internal/protocol"
)

type progress struct {
	Account   string
	Submitted bool
	Received  bool
	Released  bool
	Prepared  bool
	Files     map[string]string
	Previous  map[string]bool
	Committed bool
	Retries   int
	Next      time.Time
}

type session struct {
	certificate
	cfg                  *Config
	state                progress
	pending, id, failure string
}

func (s *session) save() error {
	raw, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return write(filepath.Join(s.pending, "state.json"), raw, 0600)
}

func installed(dir string) (*x509.Certificate, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, chainFile), filepath.Join(dir, keyFile))
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(pair.Certificate[0])
}

// Run processes the selected certificates once, without a background schedule.
func (c *Config) Run(ctx context.Context, command, name string) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	var failures []error
	found := false
	for _, cert := range c.Certificates {
		if name != "" && cert.Name != name {
			continue
		}
		found = true
		s := session{certificate: cert, cfg: c}
		if err := s.run(ctx, command); err != nil {
			s.failure = err.Error()
			if command != "status" {
				err = errors.Join(err, s.hook(context.WithoutCancel(ctx), "on_failure", "", 0))
			}
			failures = append(failures, fmt.Errorf("%s: %w", cert.Name, err))
		}
	}
	if !found {
		return errors.New("unknown certificate")
	}
	return errors.Join(failures...)
}

func (s *session) run(ctx context.Context, command string) error {
	if command != "status" {
		if err := os.MkdirAll(s.Dir, 0700); err != nil {
			return err
		}
		lock, err := os.Open(s.Dir)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return err
		}
	}
	base := filepath.Join(s.Dir, ".pending")
	entries, err := os.ReadDir(base)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		s.id = entry.Name()
		s.pending = filepath.Join(base, s.id)
		data, err := os.ReadFile(filepath.Join(s.pending, "state.json"))
		if errors.Is(err, os.ErrNotExist) && command != "status" {
			if err := os.RemoveAll(s.pending); err != nil {
				return err
			}
			s.pending, s.id = "", ""
			continue
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &s.state); err != nil {
			return err
		}
		break
	}
	if command == "status" {
		leaf, err := installed(s.Dir)
		expiry := "missing"
		if err == nil {
			expiry = leaf.NotAfter.UTC().Format(time.RFC3339)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Printf("%s not_after=%s request_id=%s\n", s.Name, expiry, s.id)
		return nil
	}
	if s.state.Committed {
		return os.RemoveAll(s.pending)
	}
	if s.state.Previous != nil {
		if err := s.rollback(ctx); err != nil {
			return err
		}
	}
	if s.state.Received {
		// Rollback must finish before discarding an expired staging directory.
		leaf, err := installed(s.pending)
		if err != nil {
			return err
		}
		if !time.Now().Before(leaf.NotAfter) {
			if !s.state.Released {
				s.releaseReceived(ctx)
			}
			if err := os.RemoveAll(s.pending); err != nil {
				return err
			}
			s.pending, s.id, s.state = "", "", progress{}
		}
	}
	if s.pending != "" {
		// A crash can leave a complete chain before the receipt is recorded.
		if !s.state.Received {
			if _, verifyErr := s.verify(s.pending); verifyErr == nil {
				s.state.Received = true
				if err := s.save(); err != nil {
					return err
				}
			}
		}
		if s.state.Received && s.state.Released {
			return s.install(ctx)
		}
	}
	if s.pending == "" {
		leaf, err := installed(s.Dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if command == "sync" && leaf != nil && s.matches(leaf) && time.Until(leaf.NotAfter) > time.Duration(*s.Days)*24*time.Hour {
			return nil
		}
		if err := s.start(); err != nil {
			return err
		}
	}
	return s.resume(ctx)
}

func (s *session) start() error {
	template := &x509.CertificateRequest{}
	for _, addr := range s.IPs {
		template.IPAddresses = append(template.IPAddresses, net.IP(addr.AsSlice()))
	}
	key, der, err := protocol.NewRequest(s.KeyType, template)
	if err != nil {
		return err
	}
	s.id = rand.Text()
	s.pending = filepath.Join(s.Dir, ".pending", s.id)
	if err := os.MkdirAll(s.pending, 0700); err != nil {
		return err
	}
	if err := write(filepath.Join(s.pending, keyFile), []byte(key), 0600); err != nil {
		return err
	}
	csr := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	if err := write(filepath.Join(s.pending, "request.pem"), csr, 0600); err != nil {
		return err
	}
	s.state = progress{Account: s.Account}
	return s.save()
}
