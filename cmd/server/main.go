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
	hostSigner, err := loadSigner(cfg.HostKeyPath)
	if err != nil {
		log.Error("load ssh host key", "error", err, "path", cfg.HostKeyPath)
		os.Exit(1)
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

func loadSigner(path string) (gossh.Signer, error) {
	if path == "" {
		path = defaultDevHostKeyPath()
		if err := ensureDevHostKey(path); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return gossh.ParsePrivateKey(data)
}

func defaultDevHostKeyPath() string {
	return filepath.Join(os.TempDir(), "ssh-docker-bridge-host_ed25519")
}

func ensureDevHostKey(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	pemBytes, err := generatePEMPrivateKey()
	if err != nil {
		return err
	}
	return os.WriteFile(path, pemBytes, 0o600)
}

func generatePEMPrivateKey() ([]byte, error) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
