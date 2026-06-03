package dockerexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/creack/pty"
)

//go:embed relay_linux_amd64
var relayLinuxAMD64 []byte

type Executor interface {
	CommandContext(context.Context, string, ...string) *exec.Cmd
}

type DefaultExecutor struct{}

func (DefaultExecutor) CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

type Runner struct {
	DockerBinary   string
	ShellCommand   string
	Executor       Executor
	LogCommand     func(string, []string)
	CurrentBinPath string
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
	helperBytes, err := embeddedRelayBinary()
	if err != nil {
		return nil, err
	}
	helperPath := relayBinaryPath(helperBytes)
	if err := r.ensureRelayBinary(ctx, containerName, helperPath, helperBytes); err != nil {
		return nil, err
	}
	cmd, err := r.newDockerPipeCommand(ctx, containerName, false, []string{"/bin/sh", "-lc", fmt.Sprintf("exec %s --host %s --port %d", shellQuoteForRemote(helperPath), shellQuoteForRemote(host), port)})
	if err != nil {
		return nil, err
	}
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
	stderrBuf := &strings.Builder{}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start docker relay: %w", err)
	}
	go func() {
		_, _ = io.Copy(stderrBuf, stderr)
	}()
	probeErr := make(chan error, 1)
	go func() {
		probeErr <- cmd.Wait()
	}()
	select {
	case waitErr := <-probeErr:
		stderrText := strings.TrimSpace(stderrBuf.String())
		if stderrText != "" {
			return nil, fmt.Errorf("docker relay exited early: %w: %s", waitErr, stderrText)
		}
		if waitErr != nil {
			return nil, fmt.Errorf("docker relay exited early: %w", waitErr)
		}
		return nil, fmt.Errorf("docker relay exited early without error")
	case <-time.After(150 * time.Millisecond):
	}
	return &processReadWriteCloser{stdin: stdin, stdout: stdout, cmd: cmd, waitCh: probeErr, stderr: stderrBuf}, nil
}

func embeddedRelayBinary() ([]byte, error) {
	if len(relayLinuxAMD64) == 0 || bytes.Equal(relayLinuxAMD64, []byte("placeholder-relay-helper")) {
		return nil, fmt.Errorf("embedded linux relay helper is missing")
	}
	return bytes.Clone(relayLinuxAMD64), nil
}

func (r Runner) ensureRelayBinary(ctx context.Context, containerName, helperPath string, helperBytes []byte) error {
	checksum := sha256.Sum256(helperBytes)
	checksumHex := hex.EncodeToString(checksum[:])
	checkCmd := fmt.Sprintf("if [ -x %s ] && command -v sha256sum >/dev/null 2>&1 && [ \"$(sha256sum %s | awk '{print $1}')\" = %s ]; then exit 0; fi; exit 1", shellQuoteForRemote(helperPath), shellQuoteForRemote(helperPath), shellQuoteForRemote(checksumHex))
	check, err := r.newDockerPipeCommand(ctx, containerName, false, []string{"/bin/sh", "-lc", checkCmd})
	if err == nil && check.Run() == nil {
		return nil
	}
	copyCmd, err := r.newDockerPipeCommand(ctx, containerName, false, []string{"/bin/sh", "-lc", fmt.Sprintf("tmp=%s.part; cat > \"$tmp\" && chmod 0755 \"$tmp\" && mv \"$tmp\" %s", shellQuoteForRemote(helperPath), shellQuoteForRemote(helperPath))})
	if err != nil {
		return err
	}
	stdin, err := copyCmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("docker relay staging stdin pipe: %w", err)
	}
	copyCmd.Stdout = io.Discard
	copyCmd.Stderr = io.Discard
	if err := copyCmd.Start(); err != nil {
		return fmt.Errorf("start docker relay staging: %w", err)
	}
	if _, err := stdin.Write(helperBytes); err != nil {
		_ = stdin.Close()
		_ = copyCmd.Wait()
		return fmt.Errorf("write docker relay binary: %w", err)
	}
	if err := stdin.Close(); err != nil {
		_ = copyCmd.Wait()
		return fmt.Errorf("close docker relay binary stdin: %w", err)
	}
	if err := copyCmd.Wait(); err != nil {
		return fmt.Errorf("stage docker relay binary: %w", err)
	}
	return nil
}

func (r Runner) currentBinaryPath() (string, error) {
	if strings.TrimSpace(r.CurrentBinPath) != "" {
		return r.CurrentBinPath, nil
	}
	return "", fmt.Errorf("current binary path is not used for embedded relay helper")
}

func (r Runner) newDockerPipeCommand(ctx context.Context, containerName string, hasPTY bool, command []string) (*exec.Cmd, error) {
	cmd, _, err := r.StartCommand(ctx, containerName, hasPTY, command)
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

func relayBinaryPath(helperBytes []byte) string {
	sum := sha256.Sum256(helperBytes)
	return path.Join("/tmp", "ssh-docker-bridge-relay-"+hex.EncodeToString(sum[:8]))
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
	waitCh <-chan error
	stderr *strings.Builder
}

func (p *processReadWriteCloser) Read(b []byte) (int, error) {
	return p.stdout.Read(b)
}

func (p *processReadWriteCloser) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}

func (p *processReadWriteCloser) CloseWrite() error {
	if p.stdin == nil {
		return nil
	}
	err := p.stdin.Close()
	p.stdin = nil
	return err
}

func (p *processReadWriteCloser) Close() error {
	closeErr := p.CloseWrite()
	if p.stdout != nil {
		_ = p.stdout.Close()
		p.stdout = nil
	}
	var waitErr error
	if p.waitCh != nil {
		waitErr = <-p.waitCh
	} else {
		waitErr = p.cmd.Wait()
	}
	if waitErr != nil {
		stderrText := strings.TrimSpace(p.stderr.String())
		if stderrText != "" {
			return fmt.Errorf("close docker relay: %w: %s", waitErr, stderrText)
		}
		return fmt.Errorf("close docker relay: %w", waitErr)
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}
