package dockerexec

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

type fakeExecutor struct {
	gotName string
	gotArgs []string
}

func (f *fakeExecutor) CommandContext(_ context.Context, name string, args ...string) *exec.Cmd {
	f.gotName = name
	f.gotArgs = append([]string(nil), args...)
	return exec.Command("echo")
}

func TestRunnerStartShellWithPTY(t *testing.T) {
	fx := &fakeExecutor{}
	runner := Runner{DockerBinary: "docker", ShellCommand: "/bin/bash", Executor: fx}
	_, ptmx, err := runner.StartShell(t.Context(), "demo", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ptmx == nil {
		t.Fatalf("expected PTY file for PTY shell")
	}
	_ = ptmx.Close()
	if fx.gotName != "docker" {
		t.Fatalf("got docker binary %q, want docker", fx.gotName)
	}
	want := []string{"exec", "-i", "-t", "demo", "env", "TERM=xterm-256color", "sh", "-lc", `if [ -x "/bin/bash" ]; then exec "/bin/bash" -il; fi; exec /bin/sh -i`}
	assertArgs(t, fx.gotArgs, want)
}

func TestRunnerStartShellWithPTYDefaultsToBashThenSh(t *testing.T) {
	fx := &fakeExecutor{}
	runner := Runner{DockerBinary: "docker", Executor: fx}
	_, ptmx, err := runner.StartShell(t.Context(), "demo", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ptmx == nil {
		t.Fatalf("expected PTY file for PTY shell")
	}
	_ = ptmx.Close()
	want := []string{"exec", "-i", "-t", "demo", "env", "TERM=xterm-256color", "sh", "-lc", `if [ -x /bin/bash ]; then exec /bin/bash -il; fi; exec /bin/sh -i`}
	assertArgs(t, fx.gotArgs, want)
}

func TestRunnerStartShellWithoutPTY(t *testing.T) {
	fx := &fakeExecutor{}
	runner := Runner{DockerBinary: "docker", ShellCommand: "/bin/sh", Executor: fx}
	_, ptmx, err := runner.StartShell(t.Context(), "demo", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ptmx != nil {
		t.Fatalf("expected no PTY file for non-PTY shell")
	}
	want := []string{"exec", "-i", "demo", "/bin/sh"}
	assertArgs(t, fx.gotArgs, want)
}

func TestRunnerStartCommandWithExecRequest(t *testing.T) {
	fx := &fakeExecutor{}
	runner := Runner{DockerBinary: "docker", Executor: fx}
	_, ptmx, err := runner.StartCommand(t.Context(), "demo", false, []string{"sh", "-lc", "pwd"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ptmx != nil {
		t.Fatalf("expected no PTY file for non-PTY exec command")
	}
	want := []string{"exec", "-i", "demo", "sh", "-lc", "pwd"}
	assertArgs(t, fx.gotArgs, want)
}

func TestRunnerStartDialBuildsEmbeddedRelayCommand(t *testing.T) {
	fx := &fakeExecutor{}
	runner := Runner{DockerBinary: "docker", Executor: fx}
	rwc, err := runner.StartDial(t.Context(), "demo", "127.0.0.1", 33001)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rwc == nil {
		t.Fatalf("expected relay connection wrapper")
	}
	_ = rwc.Close()
	if fx.gotName != "docker" {
		t.Fatalf("got docker binary %q, want docker", fx.gotName)
	}
	if len(fx.gotArgs) < 5 {
		t.Fatalf("got args %v, want docker exec relay command", fx.gotArgs)
	}
	joined := strings.Join(fx.gotArgs, " ")
	if !strings.Contains(joined, "exec /tmp/ssh-docker-bridge-relay-") {
		t.Fatalf("relay command %q does not invoke embedded relay binary", joined)
	}
	if !strings.Contains(joined, "--host '127.0.0.1' --port 33001") {
		t.Fatalf("relay command %q does not include target host/port", joined)
	}
	if !strings.Contains(joined, "chmod 0755") {
		t.Fatalf("relay staging command %q does not chmod helper", joined)
	}
}

func assertArgs(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
