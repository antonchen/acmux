package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"acmux/internal/protocol"
)

var tokenPattern = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func (s *session) challengeDir() string {
	return filepath.Join(s.Webroot, ".well-known", "acme-challenge")
}

func (s *session) prepare(ctx context.Context, challenges []protocol.Challenge) (protocol.Ready, error) {
	var ready protocol.Ready
	if len(challenges) == 0 {
		return ready, errors.New("empty challenge set")
	}
	if s.state.Files == nil {
		s.state.Files = make(map[string]string)
	}
	for _, ch := range challenges {
		if ch.Type != "http-01" || !tokenPattern.MatchString(ch.Token) || ch.Authorization == "" {
			return ready, errors.New("invalid HTTP challenge")
		}
		ready.IDs = append(ready.IDs, ch.ID)
		data, err := os.ReadFile(filepath.Join(s.challengeDir(), ch.Token))
		if err == nil {
			if string(data) != ch.Authorization {
				return ready, errors.New("challenge file conflict")
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return ready, err
		}
		s.state.Files[ch.Token] = ch.Authorization
	}
	if err := s.save(); err != nil {
		return ready, err
	}
	if !s.state.Prepared {
		if err := s.hook(ctx, "pre_challenge", "", 0); err != nil {
			return ready, err
		}
		s.state.Prepared = true
		if err := s.save(); err != nil {
			return ready, err
		}
	}
	if err := os.MkdirAll(s.challengeDir(), 0755); err != nil {
		return ready, err
	}
	for token, value := range s.state.Files {
		if err := write(filepath.Join(s.challengeDir(), token), []byte(value), 0644); err != nil {
			return ready, err
		}
	}
	return ready, nil
}

func (s *session) clean(ctx context.Context) error {
	if !s.state.Prepared && len(s.state.Files) == 0 {
		return nil
	}
	for token, value := range s.state.Files {
		path := filepath.Join(s.challengeDir(), token)
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if string(data) == value {
			if err := remove(path); err != nil {
				return err
			}
		}
		delete(s.state.Files, token)
	}
	if s.state.Prepared {
		if err := s.hook(ctx, "post_challenge", "", 0); err != nil {
			return err
		}
		s.state.Prepared = false
	}
	return s.save()
}
