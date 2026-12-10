package sshtunnel

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// authMethods are how the tunnel logs in: keys, the agent's and the key
// file's, for the jump hosts, and those then the password for Host. The
// password is Host's alone: a jump host that asked for it could log in to
// Host as the user.
func authMethods(cfg Config) (keys, host []ssh.AuthMethod, agentConn net.Conn, err error) {
	if cfg.UseAgent {
		if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
			if c, err := net.Dial("unix", sock); err == nil {
				agentConn = c
				keys = append(keys, ssh.PublicKeysCallback(agent.NewClient(c).Signers))
			}
		}
	}
	fail := func(err error) ([]ssh.AuthMethod, []ssh.AuthMethod, net.Conn, error) {
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, nil, nil, err
	}
	if cfg.KeyPath != "" {
		signer, err := loadKey(expandHome(cfg.KeyPath), cfg.KeyPassphrase)
		if err != nil {
			return fail(err)
		}
		keys = append(keys, ssh.PublicKeys(signer))
	}
	host = slices.Clone(keys)
	if cfg.Password != "" {
		host = append(host, ssh.Password(cfg.Password))
	}
	if len(host) == 0 && cfg.Ask == nil {
		return fail(errors.New("sshtunnel: no authentication method: set a password, a key file, or use an ssh agent"))
	}
	if len(cfg.Jumps) > 0 && len(keys) == 0 {
		return fail(errors.New("sshtunnel: a jump host logs in with a key file or the ssh agent, never the password: set one"))
	}
	return keys, host, agentConn, nil
}

func loadKey(path, passphrase string) (ssh.Signer, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("sshtunnel: read key: %w", err)
	}
	var signer ssh.Signer
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(pem)
	}
	if err != nil {
		return nil, fmt.Errorf("sshtunnel: parse key %s: %w", path, err)
	}
	return signer, nil
}
