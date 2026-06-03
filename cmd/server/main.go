package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/chameleon82/ssh-docker-bridge/internal/auth"
	"github.com/chameleon82/ssh-docker-bridge/internal/config"
	"github.com/chameleon82/ssh-docker-bridge/internal/dockerexec"
	"github.com/chameleon82/ssh-docker-bridge/internal/server"
	gossh "golang.org/x/crypto/ssh"
)

func main() {

	if len(os.Args) > 1 && os.Args[1] == "__relay" {
		if err := runRelay(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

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
		DockerBinary:   cfg.DockerBinary,
		ShellCommand:   cfg.ShellCommand,
		CurrentBinPath: currentBinaryPath(),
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

func runRelay(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("__relay", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host := fs.String("host", "", "target host")
	port := fs.Int("port", 0, "target port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*host) == "" {
		return errors.New("relay host is required")
	}
	if *port <= 0 || *port > 65535 {
		return errors.New("relay port must be between 1 and 65535")
	}
	conn, err := net.Dial("tcp", net.JoinHostPort(*host, strconv.Itoa(*port)))
	if err != nil {
		return fmt.Errorf("relay dial %s:%d: %w", *host, *port, err)
	}
	defer conn.Close()

	errCh := make(chan error, 2)
	go func() {
		_, err := io.Copy(conn, stdin)
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			_ = tcpConn.CloseWrite()
		}
		errCh <- err
	}()
	go func() {
		_, err := io.Copy(stdout, conn)
		errCh <- err
	}()

	var firstErr error
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func currentBinaryPath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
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
