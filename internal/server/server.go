package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os/exec"
	"sync"

	"github.com/chameleon82/ssh-docker-bridge/internal/auth"
	"github.com/chameleon82/ssh-docker-bridge/internal/dockerexec"
	gossh "golang.org/x/crypto/ssh"
)

type Server struct {
	log        *slog.Logger
	hostSigner gossh.Signer
	authorizer auth.Authorizer
	runner     dockerexec.Runner
}

func New(log *slog.Logger, hostSigner gossh.Signer, authorizer auth.Authorizer, runner dockerexec.Runner) *Server {
	if log == nil {
		log = slog.Default()
	}
	if authorizer == nil {
		authorizer = auth.AllowAllAuthorizer{}
	}
	return &Server{
		log:        log,
		hostSigner: hostSigner,
		authorizer: authorizer,
		runner:     runner,
	}
}

func (s *Server) ListenAndServe(ctx context.Context, bindAddr string) error {
	cfg := s.ServerConfig(ctx)
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", bindAddr, err)
	}
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	s.log.InfoContext(ctx, "ssh docker library is listening", "bind", bindAddr)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept ssh connection: %w", err)
		}
		s.log.InfoContext(ctx, "tcp connection accepted", "remote_addr", conn.RemoteAddr().String())
		go s.ServeConn(ctx, conn, cfg)
	}
}

func (s *Server) ServerConfig(ctx context.Context) *gossh.ServerConfig {
	cfg := &gossh.ServerConfig{
		NoClientAuth: true,
		PublicKeyCallback: func(meta gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			return s.authorize(ctx, meta, key)
		},
	}
	cfg.AddHostKey(s.hostSigner)
	return cfg
}

func (s *Server) ServeConn(ctx context.Context, conn net.Conn, cfg *gossh.ServerConfig) {
	defer conn.Close()
	sshConn, chans, reqs, err := gossh.NewServerConn(conn, cfg)
	if err != nil {
		s.log.WarnContext(ctx, "ssh handshake failed", "error", err, "remote_addr", conn.RemoteAddr().String())
		return
	}
	defer sshConn.Close()
	if sshConn.Permissions == nil {
		sshConn.Permissions = &gossh.Permissions{}
	}
	if sshConn.Permissions.Extensions == nil {
		containerName, normalizeErr := auth.NormalizeContainerName(sshConn.User())
		if normalizeErr != nil {
			s.log.WarnContext(ctx, "ssh user normalization failed", "error", normalizeErr, "ssh_user", sshConn.User(), "remote_addr", conn.RemoteAddr().String())
			return
		}
		request := auth.Request{
			ContainerName: containerName,
			SSHUser:       sshConn.User(),
			RemoteAddr:    sshConn.RemoteAddr(),
		}
		if err := s.authorizer.Authorize(ctx, request); err != nil {
			s.log.WarnContext(ctx, "ssh authorization failed", "error", err, "ssh_user", sshConn.User(), "container_name", containerName, "remote_addr", conn.RemoteAddr().String())
			return
		}
		sshConn.Permissions.Extensions = map[string]string{"container_name": containerName}
	}
	s.log.InfoContext(ctx, "ssh handshake completed", "ssh_user", sshConn.User(), "remote_addr", conn.RemoteAddr().String(), "container_name", sshConn.Permissions.Extensions["container_name"])
	go discardRequests(reqs)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(gossh.UnknownChannelType, "only session channels are supported")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			s.log.WarnContext(ctx, "accept ssh channel failed", "error", err)
			continue
		}
		go s.handleSession(ctx, sshConn, channel, requests)
	}
}

func (s *Server) authorize(ctx context.Context, meta gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
	containerName, err := auth.NormalizeContainerName(meta.User())
	if err != nil {
		return nil, err
	}
	request := auth.Request{
		ContainerName: containerName,
		SSHUser:       meta.User(),
		RemoteAddr:    meta.RemoteAddr(),
		PublicKey:     key,
		Fingerprint:   gossh.FingerprintSHA256(key),
	}
	if err := s.authorizer.Authorize(ctx, request); err != nil {
		return nil, err
	}
	return &gossh.Permissions{Extensions: map[string]string{"container_name": containerName}}, nil
}

func (s *Server) handleSession(ctx context.Context, sshConn *gossh.ServerConn, channel gossh.Channel, requests <-chan *gossh.Request) {
	containerName := sshConn.Permissions.Extensions["container_name"]
	spec := sessionSpec{rows: defaultRows, cols: defaultCols}
	seenTypes := make(map[string]struct{}, 4)
	for req := range requests {
		if _, seen := seenTypes[req.Type]; !seen {
			seenTypes[req.Type] = struct{}{}
			s.log.InfoContext(ctx, "ssh session request observed", "ssh_user", sshConn.User(), "container_name", containerName, "request_type", req.Type, "want_reply", req.WantReply)
		}
		switch req.Type {
		case "pty-req":
			spec.ptyRequested = true
			decoded, ok := decodePTYRequest(req.Payload)
			if ok {
				if decoded.Columns > 0 {
					spec.cols = uint16(decoded.Columns)
				}
				if decoded.Rows > 0 {
					spec.rows = uint16(decoded.Rows)
				}
				s.log.InfoContext(ctx, "ssh pty requested", "ssh_user", sshConn.User(), "container_name", containerName, "columns", decoded.Columns, "rows", decoded.Rows, "term", decoded.Term)
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "shell":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			s.log.InfoContext(ctx, "ssh shell requested", "ssh_user", sshConn.User(), "container_name", containerName, "pty", spec.ptyRequested)
			s.runShell(ctx, channel, requests, containerName, spec.ptyRequested)
			return
		case "exec":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			_, _ = io.WriteString(channel, "exec requests are not supported yet; open a shell session instead\n")
			_ = sendExitStatus(channel, 1)
			return
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
	_ = channel.Close()
}

func (s *Server) runShell(ctx context.Context, channel gossh.Channel, requests <-chan *gossh.Request, containerName string, ptyRequested bool) {
	cmd, ptmx, err := s.runner.StartShell(ctx, containerName, ptyRequested)
	if err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("failed to start docker shell: %v\n", err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	s.log.InfoContext(ctx, "docker shell command prepared", "container_name", containerName, "pty", ptyRequested, "path", cmd.Path, "args", fmt.Sprintf("%q", cmd.Args))

	go handleSessionRequests(requests, channel)

	if ptmx != nil {
		defer func() { _ = ptmx.Close() }()
		if err := cmd.Start(); err != nil {
			_, _ = io.WriteString(channel, fmt.Sprintf("docker exec start failed: %v\n", err))
			closeSessionChannel(ctx, s.log, channel, containerName, 1)
			return
		}
		s.log.InfoContext(ctx, "docker shell started", "container_name", containerName, "pty", ptyRequested, "pid", cmd.Process.Pid, "stdio_mode", "pty")

		go func() {
			_, _ = io.Copy(ptmx, channel)
			_ = ptmx.Close()
		}()
		go func() {
			_, _ = io.Copy(channel, ptmx)
		}()

		waitErr := cmd.Wait()
		exitCode := exitCode(waitErr)
		if waitErr != nil {
			s.log.WarnContext(ctx, "docker shell exited with error", "container_name", containerName, "exit_code", exitCode, "error", waitErr)
		} else {
			s.log.InfoContext(ctx, "docker shell exited", "container_name", containerName, "exit_code", exitCode)
		}

		closeSessionChannel(ctx, s.log, channel, containerName, exitCode)
		return
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("docker exec stdin pipe failed: %v\n", err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("docker exec stdout pipe failed: %v\n", err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("docker exec stderr pipe failed: %v\n", err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	if err := cmd.Start(); err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("docker exec start failed: %v\n", err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	s.log.InfoContext(ctx, "docker shell started", "container_name", containerName, "pty", ptyRequested, "pid", cmd.Process.Pid, "stdio_mode", "pipes")

	var streamWg sync.WaitGroup
	streamWg.Add(3)
	go func() {
		defer streamWg.Done()
		_, _ = io.Copy(stdin, channel)
		_ = stdin.Close()
	}()
	go func() { defer streamWg.Done(); _, _ = io.Copy(channel, stdout) }()
	go func() { defer streamWg.Done(); _, _ = io.Copy(channel.Stderr(), stderr) }()
	waitErr := cmd.Wait()
	_ = stdin.Close()
	streamWg.Wait()

	exitCode := exitCode(waitErr)
	if waitErr != nil {
		s.log.WarnContext(ctx, "docker shell exited with error", "container_name", containerName, "exit_code", exitCode, "error", waitErr)
	} else {
		s.log.InfoContext(ctx, "docker shell exited", "container_name", containerName, "exit_code", exitCode)
	}
	closeSessionChannel(ctx, s.log, channel, containerName, exitCode)
}

type sessionSpec struct {
	ptyRequested bool
	rows         uint16
	cols         uint16
}

const (
	defaultRows = 24
	defaultCols = 80
)

type ptyRequest struct {
	Term            string
	Columns         uint32
	Rows            uint32
	PixelWidth      uint32
	PixelHeight     uint32
	EncodedTerminal string `ssh:"rest"`
}

func decodePTYRequest(payload []byte) (ptyRequest, bool) {
	if len(payload) == 0 {
		return ptyRequest{}, false
	}
	var req ptyRequest
	if err := gossh.Unmarshal(payload, &req); err != nil {
		return ptyRequest{}, false
	}
	return req, true
}

func handleSessionRequests(requests <-chan *gossh.Request, channel gossh.Channel) {
	for req := range requests {
		switch req.Type {
		case "window-change", "signal":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "env":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func closeSessionChannel(ctx context.Context, log *slog.Logger, channel gossh.Channel, containerName string, exitCode int) {
	if err := sendExitStatus(channel, exitCode); err != nil {
		log.WarnContext(ctx, "send ssh exit status failed", "container_name", containerName, "exit_code", exitCode, "error", err)
	}
	closeWhenDone(ctx, log, channel, containerName)
}

func closeWhenDone(ctx context.Context, log *slog.Logger, channel gossh.Channel, containerName string) {
	if err := channel.CloseWrite(); err != nil && !errors.Is(err, io.EOF) {
		log.WarnContext(ctx, "ssh channel close write failed", "container_name", containerName, "error", err)
	}
	if err := channel.Close(); err != nil && !errors.Is(err, io.EOF) {
		log.WarnContext(ctx, "ssh channel close failed", "container_name", containerName, "error", err)
	}
}

func discardRequests(reqs <-chan *gossh.Request) {
	for req := range reqs {
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
	}
}

func sendExitStatus(channel gossh.Channel, code int) error {
	status := struct{ Status uint32 }{Status: uint32(code)}
	_, err := channel.SendRequest("exit-status", false, gossh.Marshal(&status))
	return err
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
