package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chameleon82/ssh-docker-bridge/internal/auth"
	"github.com/chameleon82/ssh-docker-bridge/internal/config"
	"github.com/chameleon82/ssh-docker-bridge/internal/dockerexec"
	"github.com/chameleon82/ssh-docker-bridge/internal/server"
	gossh "golang.org/x/crypto/ssh"
)

func main() {
	log := slog.Default()
	cfg, err := config.FromEnv()
	if err != nil {
		log.Error("load config", "error", err)
		os.Exit(1)
	}
	hostSigner, hostPublicKeyPath, err := loadSigner(cfg.HostKeyPath, cfg.HostKeyStablePath)
	if err != nil {
		log.Error("load ssh host key", "error", err, "path", cfg.HostKeyPath)
		os.Exit(1)
	}
	if cfg.PrintHostPublicKeyHint {
		logHostKeySetupHint(log, hostPublicKeyPath, hostSigner.PublicKey())
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	runner := dockerexec.Runner{
		DockerBinary: cfg.DockerBinary,
		ShellCommand: cfg.ShellCommand,
	}
	if cfg.LogDockerCommands {
		runner.LogCommand = func(name string, args []string) {
			log.Info("docker exec", "command", fmt.Sprintf("%s %v", name, args))
		}
	}
	srv := server.New(log, hostSigner, auth.AllowAllAuthorizer{}, runner)
	if err := srv.ListenAndServe(ctx, cfg.BindAddress); err != nil {
		log.Error("ssh docker library stopped", "error", err)
		os.Exit(1)
	}
}

func loadSigner(path string, publicKeyPath string) (gossh.Signer, string, error) {
	if path == "" {
		path = defaultDevHostKeyPath()
	}
	if publicKeyPath == "" {
		publicKeyPath = path + ".pub"
	}
	if err := ensureDevHostKey(path, publicKeyPath); err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	signer, err := gossh.ParsePrivateKey(data)
	if err != nil {
		return nil, "", err
	}
	return signer, publicKeyPath, nil
}

func defaultDevHostKeyPath() string {
	return filepath.Join(os.TempDir(), "ssh-docker-bridge-host_ed25519")
}

func ensureDevHostKey(path string, publicKeyPath string) error {
	if _, err := os.Stat(path); err == nil {
		return ensurePublicKeyFile(path, publicKeyPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	pemBytes, authorizedKey, err := generateHostKeyFiles()
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(publicKeyPath, authorizedKey, 0o644); err != nil {
		return err
	}
	return nil
}

func ensurePublicKeyFile(privateKeyPath string, publicKeyPath string) error {
	if _, err := os.Stat(publicKeyPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := os.ReadFile(privateKeyPath)
	if err != nil {
		return err
	}
	signer, err := gossh.ParsePrivateKey(data)
	if err != nil {
		return err
	}
	return os.WriteFile(publicKeyPath, gossh.MarshalAuthorizedKey(signer.PublicKey()), 0o644)
}

func generateHostKeyFiles() ([]byte, []byte, error) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, nil, err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	signer, err := gossh.NewSignerFromKey(privateKey)
	if err != nil {
		return nil, nil, err
	}
	return pemBytes, gossh.MarshalAuthorizedKey(signer.PublicKey()), nil
}

func logHostKeySetupHint(log *slog.Logger, publicKeyPath string, publicKey gossh.PublicKey) {
	log.Info("ssh host key ready",
		"known_hosts_file", filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts"),
		"host_public_key_file", publicKeyPath,
		"fingerprint", gossh.FingerprintSHA256(publicKey),
		"add_host_command", fmt.Sprintf("mkdir -p ~/.ssh && touch ~/.ssh/known_hosts && ssh-keygen -R '[localhost]:2222' >/dev/null 2>&1; cat %s >> ~/.ssh/known_hosts", shellQuote(publicKeyPath)),
	)
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
