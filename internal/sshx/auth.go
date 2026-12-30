package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Prompt is a question for the user during connection setup.
type Prompt struct {
	Host    string `json:"host"`
	Kind    string `json:"kind"` // "password", "passphrase", "code" or "hostkey"
	Message string `json:"message"`
	Secret  bool   `json:"secret"`
}

// Asker shows a prompt and returns the answer. For "hostkey" the answer is "yes" or "no".
type Asker func(ctx context.Context, p Prompt) (string, error)

// ErrNeedsUser is returned by askers that may not disturb the user.
var ErrNeedsUser = errors.New("sign-in needs your input; connect again")

// Secrets remembers unlocked keys and passwords in memory, so a dropped
// connection can come back without asking again. Nothing is written to disk.
type Secrets struct {
	mu        sync.Mutex
	keys      map[string]ssh.Signer
	passwords map[string]string
}

func NewSecrets() *Secrets {
	return &Secrets{keys: map[string]ssh.Signer{}, passwords: map[string]string{}}
}

func (s *Secrets) key(path string) ssh.Signer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[path]
}

func (s *Secrets) setKey(path string, k ssh.Signer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[path] = k
}

func (s *Secrets) takePassword(who string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.passwords[who]
	delete(s.passwords, who)
	return p
}

func (s *Secrets) setPassword(who, p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.passwords[who] = p
}

// lazySigner offers an encrypted key's public half, and asks for the
// passphrase only once the server has said it would accept that key.
type lazySigner struct {
	pub    ssh.PublicKey
	unlock func() (ssh.Signer, error)
}

func (l *lazySigner) PublicKey() ssh.PublicKey { return l.pub }

func (l *lazySigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return l.SignWithAlgorithm(rand, data, "")
}

func (l *lazySigner) SignWithAlgorithm(rand io.Reader, data []byte, algo string) (*ssh.Signature, error) {
	s, err := l.unlock()
	if err != nil {
		return nil, err
	}
	if as, ok := s.(ssh.AlgorithmSigner); ok && algo != "" {
		return as.SignWithAlgorithm(rand, data, algo)
	}
	return s.Sign(rand, data)
}

func (d *Dialer) authMethods(ctx context.Context, r *Resolved) ([]ssh.AuthMethod, func(ok bool)) {
	var agentConn net.Conn
	used := "" // remembered only if sign-in succeeds
	who := r.User + "@" + r.HostName + ":" + r.Port

	signers := func() ([]ssh.Signer, error) {
		files := d.fileSigners(ctx, r)
		var fromAgent []ssh.Signer
		if conn, err := dialAgent(r.IdentityAgent); err == nil {
			agentConn = conn
			fromAgent, _ = agent.NewClient(conn).Signers()
		}
		return orderSigners(files, fromAgent, r.IdentityOnly), nil
	}

	password := func(kind, msg string) (string, error) {
		if p := d.Secrets.takePassword(who); p != "" && kind == "password" {
			return p, nil
		}
		return d.Ask(ctx, Prompt{Host: r.Target, Kind: kind, Message: msg, Secret: true})
	}
	methods := []ssh.AuthMethod{
		ssh.PublicKeysCallback(signers),
		ssh.RetryableAuthMethod(ssh.KeyboardInteractive(func(_, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i, q := range questions {
				if len(questions) == 1 && !echos[i] && looksLikePassword(q) {
					p, err := password("password", "Password for "+who)
					if err != nil {
						return nil, err
					}
					used = p
					answers[i] = p
					continue
				}
				msg := q
				if instruction != "" {
					msg = instruction + "\n" + q
				}
				a, err := d.Ask(ctx, Prompt{Host: r.Target, Kind: "code", Message: msg, Secret: !echos[i]})
				if err != nil {
					return nil, err
				}
				answers[i] = a
			}
			return answers, nil
		}), 3),
		ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
			p, err := password("password", "Password for "+who)
			if err == nil {
				used = p
			}
			return p, err
		}), 3),
	}
	return methods, func(ok bool) {
		if ok && used != "" {
			d.Secrets.setPassword(who, used)
		}
		if agentConn != nil {
			agentConn.Close()
		}
	}
}

// fileSigners loads the configured identity files. Unreadable ones are skipped,
// as ssh does.
func (d *Dialer) fileSigners(ctx context.Context, r *Resolved) []ssh.Signer {
	var out []ssh.Signer
	for _, path := range r.IdentityFiles {
		s := d.Secrets.key(path)
		if s == nil {
			pem, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			s, err = ssh.ParsePrivateKey(pem)
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				pub := missing.PublicKey
				if pub == nil {
					pub = readPublicKey(path + ".pub")
				}
				if pub == nil {
					continue
				}
				s = &lazySigner{pub: pub, unlock: func() (ssh.Signer, error) { return d.unlock(ctx, r, path, pem) }}
			} else if err != nil {
				continue
			} else {
				d.Secrets.setKey(path, s)
			}
		}
		if cert, ok := readPublicKey(path + "-cert.pub").(*ssh.Certificate); ok {
			if cs, err := ssh.NewCertSigner(cert, s); err == nil {
				out = append(out, cs)
			}
		}
		out = append(out, s)
	}
	return out
}

func (d *Dialer) unlock(ctx context.Context, r *Resolved, path string, pem []byte) (ssh.Signer, error) {
	if s := d.Secrets.key(path); s != nil {
		return s, nil
	}
	msg := "Passphrase for " + path
	for range 3 {
		pass, err := d.Ask(ctx, Prompt{Host: r.Target, Kind: "passphrase", Message: msg, Secret: true})
		if err != nil {
			return nil, err
		}
		if s, err := ssh.ParsePrivateKeyWithPassphrase(pem, []byte(pass)); err == nil {
			d.Secrets.setKey(path, s)
			return s, nil
		}
		msg = "That passphrase did not work. Passphrase for " + path
	}
	return nil, fmt.Errorf("could not unlock %s", path)
}

// orderSigners puts keys named in the config first, so servers with a low
// attempt limit see the right key early. An agent copy of a file key wins,
// because it never needs a passphrase.
func orderSigners(files, fromAgent []ssh.Signer, only bool) []ssh.Signer {
	id := func(s ssh.Signer) string { return string(s.PublicKey().Marshal()) }
	byID := map[string]ssh.Signer{}
	for _, s := range fromAgent {
		byID[id(s)] = s
	}
	var out []ssh.Signer
	seen := map[string]bool{}
	for _, s := range files {
		k := id(s)
		if seen[k] {
			continue
		}
		seen[k] = true
		if a, ok := byID[k]; ok {
			s = a
		}
		out = append(out, s)
	}
	if !only {
		for _, s := range fromAgent {
			if !seen[id(s)] {
				out = append(out, s)
			}
		}
	}
	return out
}

func readPublicKey(path string) ssh.PublicKey {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	k, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		return nil
	}
	return k
}
