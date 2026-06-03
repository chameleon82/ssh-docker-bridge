package dockerexec

import (
	"context"
	"fmt"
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
	if hasPTY {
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

func shellStartupCommand(shellCommand string) string {
	shellCommand = strings.TrimSpace(shellCommand)
	if shellCommand == "" || shellCommand == "/bin/sh" {
		return `if [ -x /bin/bash ]; then exec /bin/bash -il; fi; exec /bin/sh -i`
	}
	return fmt.Sprintf(`if [ -x %q ]; then exec %q -il; fi; exec /bin/sh -i`, shellCommand, shellCommand)
}
