package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os/exec"
	"strings"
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
	go s.handleConnRequests(ctx, sshConn, reqs)
	for newChannel := range chans {
		switch newChannel.ChannelType() {
		case "session":
			channel, requests, err := newChannel.Accept()
			if err != nil {
				s.log.WarnContext(ctx, "accept ssh channel failed", "error", err)
				continue
			}
			go s.handleSession(ctx, sshConn, channel, requests)
		case "direct-tcpip":
			go s.handleDirectTCPIP(ctx, sshConn, newChannel)
		default:
			s.log.WarnContext(ctx, "ssh channel type rejected", "ssh_user", sshConn.User(), "container_name", sshConn.Permissions.Extensions["container_name"], "channel_type", newChannel.ChannelType())
			_ = newChannel.Reject(gossh.UnknownChannelType, "only session and direct-tcpip channels are supported")
		}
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
			command, ok := decodeExecRequest(req.Payload)
			if !ok || len(command) == 0 {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				_, _ = io.WriteString(channel, "exec request is empty or invalid\n")
				closeSessionChannel(ctx, s.log, channel, containerName, 1)
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			s.log.InfoContext(ctx, "ssh exec requested", "ssh_user", sshConn.User(), "container_name", containerName, "command", command)
			s.runExec(ctx, channel, requests, containerName, spec.ptyRequested, command)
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
	s.runCommand(ctx, channel, requests, containerName, ptyRequested, nil, "shell")
}

func (s *Server) runExec(ctx context.Context, channel gossh.Channel, requests <-chan *gossh.Request, containerName string, ptyRequested bool, command []string) {
	s.runCommand(ctx, channel, requests, containerName, ptyRequested, command, "exec")
}

func (s *Server) runCommand(ctx context.Context, channel gossh.Channel, requests <-chan *gossh.Request, containerName string, ptyRequested bool, command []string, requestType string) {
	cmd, ptmx, err := s.runner.StartCommand(ctx, containerName, ptyRequested, command)
	if err != nil {
		_, _ = io.WriteString(channel, fmt.Sprintf("failed to start docker %s: %v\n", requestType, err))
		closeSessionChannel(ctx, s.log, channel, containerName, 1)
		return
	}
	s.log.InfoContext(ctx, "docker command prepared", "container_name", containerName, "pty", ptyRequested, "request_type", requestType, "path", cmd.Path, "args", fmt.Sprintf("%q", cmd.Args))

	go handleSessionRequests(requests, channel)

	if ptmx != nil {
		defer func() { _ = ptmx.Close() }()
		if err := cmd.Start(); err != nil {
			_, _ = io.WriteString(channel, fmt.Sprintf("docker exec start failed: %v\n", err))
			closeSessionChannel(ctx, s.log, channel, containerName, 1)
			return
		}
		s.log.InfoContext(ctx, "docker command started", "container_name", containerName, "pty", ptyRequested, "request_type", requestType, "pid", cmd.Process.Pid, "stdio_mode", "pty")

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
			s.log.WarnContext(ctx, "docker command exited with error", "container_name", containerName, "request_type", requestType, "exit_code", exitCode, "error", waitErr)
		} else {
			s.log.InfoContext(ctx, "docker command exited", "container_name", containerName, "request_type", requestType, "exit_code", exitCode)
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
	s.log.InfoContext(ctx, "docker command started", "container_name", containerName, "pty", ptyRequested, "request_type", requestType, "pid", cmd.Process.Pid, "stdio_mode", "pipes")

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
		s.log.WarnContext(ctx, "docker command exited with error", "container_name", containerName, "request_type", requestType, "exit_code", exitCode, "error", waitErr)
	} else {
		s.log.InfoContext(ctx, "docker command exited", "container_name", containerName, "request_type", requestType, "exit_code", exitCode)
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

type execRequest struct {
	Command string
}

type directTCPIPChannelData struct {
	DestAddr   string
	DestPort   uint32
	OriginAddr string
	OriginPort uint32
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

func decodeExecRequest(payload []byte) ([]string, bool) {
	if len(payload) == 0 {
		return nil, false
	}
	var req execRequest
	if err := gossh.Unmarshal(payload, &req); err != nil {
		return nil, false
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return nil, false
	}
	return []string{"sh", "-lc", command}, true
}

func (s *Server) handleDirectTCPIP(ctx context.Context, sshConn *gossh.ServerConn, newChannel gossh.NewChannel) {
	containerName := sshConn.Permissions.Extensions["container_name"]
	var req directTCPIPChannelData
	if err := gossh.Unmarshal(newChannel.ExtraData(), &req); err != nil {
		s.log.WarnContext(ctx, "ssh direct-tcpip payload invalid", "ssh_user", sshConn.User(), "container_name", containerName, "error", err)
		_ = newChannel.Reject(gossh.ConnectionFailed, "invalid direct-tcpip payload")
		return
	}
	if strings.TrimSpace(req.DestAddr) == "" || req.DestPort == 0 {
		s.log.WarnContext(ctx, "ssh direct-tcpip destination invalid", "ssh_user", sshConn.User(), "container_name", containerName, "dest_addr", req.DestAddr, "dest_port", req.DestPort)
		_ = newChannel.Reject(gossh.ConnectionFailed, "invalid direct-tcpip destination")
		return
	}

	targetAddress := net.JoinHostPort(req.DestAddr, fmt.Sprintf("%d", req.DestPort))
	s.log.InfoContext(ctx, "ssh direct-tcpip requested", "ssh_user", sshConn.User(), "container_name", containerName, "target", targetAddress, "origin_addr", req.OriginAddr, "origin_port", req.OriginPort)

	upstream, err := s.runner.StartDial(ctx, containerName, req.DestAddr, req.DestPort)
	if err != nil {
		s.log.WarnContext(ctx, "ssh direct-tcpip dial failed", "ssh_user", sshConn.User(), "container_name", containerName, "target", targetAddress, "error", err)
		_ = newChannel.Reject(gossh.ConnectionFailed, err.Error())
		return
	}

	channel, requests, err := newChannel.Accept()
	if err != nil {
		_ = upstream.Close()
		s.log.WarnContext(ctx, "ssh direct-tcpip accept failed", "ssh_user", sshConn.User(), "container_name", containerName, "target", targetAddress, "error", err)
		return
	}
	go discardRequests(requests)

	var copyWg sync.WaitGroup
	copyWg.Add(2)
	go func() {
		defer copyWg.Done()
		_, _ = io.Copy(upstream, channel)
		if closer, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = closer.CloseWrite()
		} else {
			_ = upstream.Close()
		}
	}()
	go func() {
		defer copyWg.Done()
		_, _ = io.Copy(channel, upstream)
		if closer, ok := channel.(interface{ CloseWrite() error }); ok {
			_ = closer.CloseWrite()
		}
	}()
	go func() {
		copyWg.Wait()
		_ = upstream.Close()
		_ = channel.Close()
	}()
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

func (s *Server) handleConnRequests(ctx context.Context, sshConn *gossh.ServerConn, reqs <-chan *gossh.Request) {
	containerName := sshConn.Permissions.Extensions["container_name"]
	for req := range reqs {
		s.log.InfoContext(ctx, "ssh connection request observed", "ssh_user", sshConn.User(), "container_name", containerName, "request_type", req.Type, "want_reply", req.WantReply)
		switch req.Type {
		case "tcpip-forward", "cancel-tcpip-forward":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			s.log.WarnContext(ctx, "ssh global forwarding request rejected", "ssh_user", sshConn.User(), "container_name", containerName, "request_type", req.Type)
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
