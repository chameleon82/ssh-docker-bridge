package dockerexec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/creack/pty"
)

type Executor interface {
	CommandContext(context.Context, string, ...string) *exec.Cmd
}

type DefaultExecutor struct{}

func (DefaultExecutor) CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

type Runner struct {
	DockerBinary string
	ShellCommand string
	Executor     Executor
	LogCommand   func(string, []string)
}

func (r Runner) StartShell(ctx context.Context, containerName string, hasPTY bool) (*exec.Cmd, *os.File, error) {
	return r.StartCommand(ctx, containerName, hasPTY, nil)
}

func (r Runner) StartCommand(ctx context.Context, containerName string, hasPTY bool, command []string) (*exec.Cmd, *os.File, error) {
	containerName = strings.TrimSpace(containerName)
	if containerName == "" {
		return nil, nil, fmt.Errorf("container name is empty")
	}
	dockerBinary := strings.TrimSpace(r.DockerBinary)
	if dockerBinary == "" {
		dockerBinary = "docker"
	}
	shellCommand := strings.TrimSpace(r.ShellCommand)
	if shellCommand == "" {
		shellCommand = "/bin/sh"
	}
	args := []string{"exec", "-i"}
	if hasPTY {
		args = append(args, "-t")
	}
	args = append(args, containerName)
	if len(command) > 0 {
		args = append(args, command...)
	} else if hasPTY {
		args = append(args, "env", "TERM=xterm-256color", "sh", "-lc", shellStartupCommand(shellCommand))
	} else {
		args = append(args, shellCommand)
	}
	executor := r.Executor
	if executor == nil {
		executor = DefaultExecutor{}
	}
	if r.LogCommand != nil {
		r.LogCommand(dockerBinary, args)
	}
	cmd := executor.CommandContext(ctx, dockerBinary, args...)
	if !hasPTY {
		return cmd, nil, nil
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		return nil, nil, fmt.Errorf("open pty: %w", err)
	}
	cmd.Stdin = tty
	cmd.Stdout = tty
	cmd.Stderr = tty
	return cmd, ptmx, nil
}

func (r Runner) StartDial(ctx context.Context, containerName, host string, port uint32) (io.ReadWriteCloser, error) {
	containerName = strings.TrimSpace(containerName)
	if containerName == "" {
		return nil, fmt.Errorf("container name is empty")
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("host is empty")
	}
	dockerBinary := strings.TrimSpace(r.DockerBinary)
	if dockerBinary == "" {
		dockerBinary = "docker"
	}
	pythonCode := `import os, select, socket, sys, time
host = sys.argv[1]
port = int(sys.argv[2])
last_err = None
sock = None
for _ in range(150):
    try:
        sock = socket.create_connection((host, port), timeout=1.0)
        sock.settimeout(None)
        break
    except OSError as exc:
        last_err = exc
        time.sleep(0.2)
if sock is None:
    print(f"relay connect failed to {host}:{port}: {last_err}", file=sys.stderr)
    sys.exit(1)

stdin_fd = sys.stdin.fileno()
sock_fd = sock.fileno()
stdin_open = True
while True:
    read_list = [sock_fd]
    if stdin_open:
        read_list.append(stdin_fd)
    readable, _, _ = select.select(read_list, [], [])
    if stdin_fd in readable:
        data = os.read(stdin_fd, 65536)
        if not data:
            stdin_open = False
            try:
                sock.shutdown(socket.SHUT_WR)
            except OSError:
                pass
        else:
            sock.sendall(data)
    if sock_fd in readable:
        data = sock.recv(65536)
        if not data:
            break
        sys.stdout.buffer.write(data)
        sys.stdout.buffer.flush()`
	relayCmd := fmt.Sprintf("py=$(command -v python3 || command -v python); if [ -z \"$py\" ]; then echo 'python interpreter not found' >&2; exit 127; fi; exec \"$py\" -u -c %s %s %d", shellQuoteForRemote(pythonCode), shellQuoteForRemote(host), port)
	args := []string{"exec", "-i", containerName, "/bin/sh", "-lc", relayCmd}
	executor := r.Executor
	if executor == nil {
		executor = DefaultExecutor{}
	}
	if r.LogCommand != nil {
		r.LogCommand(dockerBinary, args)
	}
	cmd := executor.CommandContext(ctx, dockerBinary, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("docker relay stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("docker relay stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("docker relay stderr pipe: %w", err)
	}
	stderrBuf := &bytes.Buffer{}
	go func() {
		_, _ = io.Copy(stderrBuf, stderr)
	}()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start docker relay: %w", err)
	}
	return &processReadWriteCloser{stdin: stdin, stdout: stdout, cmd: cmd, stderr: stderrBuf}, nil
}

func shellStartupCommand(shellCommand string) string {
	shellCommand = strings.TrimSpace(shellCommand)
	if shellCommand == "" || shellCommand == "/bin/sh" {
		return `if [ -x /bin/bash ]; then exec /bin/bash -il; fi; exec /bin/sh -i`
	}
	return fmt.Sprintf(`if [ -x %q ]; then exec %q -il; fi; exec /bin/sh -i`, shellCommand, shellCommand)
}

func shellQuoteForRemote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

type processReadWriteCloser struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cmd    *exec.Cmd
	stderr *bytes.Buffer
}

func (p *processReadWriteCloser) Read(b []byte) (int, error) {
	return p.stdout.Read(b)
}

func (p *processReadWriteCloser) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}

func (p *processReadWriteCloser) Close() error {
	closeErr := p.stdin.Close()
	waitErr := p.cmd.Wait()
	if waitErr != nil {
		stderrText := strings.TrimSpace(p.stderr.String())
		if stderrText != "" {
			return fmt.Errorf("docker relay wait: %w: %s", waitErr, stderrText)
		}
		return fmt.Errorf("docker relay wait: %w", waitErr)
	}
	if closeErr != nil {
		return fmt.Errorf("docker relay stdin close: %w", closeErr)
	}
	return nil
}
