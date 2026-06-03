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

func TestRunnerStartDialBuildsDockerRelayCommand(t *testing.T) {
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
	if len(fx.gotArgs) < 6 {
		t.Fatalf("got args %v, want docker exec relay command", fx.gotArgs)
	}
	if fx.gotArgs[0] != "exec" || fx.gotArgs[1] != "-i" || fx.gotArgs[2] != "demo" || fx.gotArgs[3] != "/bin/sh" || fx.gotArgs[4] != "-lc" {
		t.Fatalf("got args %v, want docker exec -i demo /bin/sh -lc ...", fx.gotArgs)
	}
	relayCmd := fx.gotArgs[5]
	if !strings.Contains(relayCmd, "command -v python3 || command -v python") {
		t.Fatalf("relay command %q does not look up python interpreter", relayCmd)
	}
	if !strings.Contains(relayCmd, "exec \"$py\" -u -c") {
		t.Fatalf("relay command %q does not execute python relay", relayCmd)
	}
	if !strings.Contains(relayCmd, "127.0.0.1") || !strings.Contains(relayCmd, "33001") {
		t.Fatalf("relay command %q does not include target host and port", relayCmd)
	}
}

type fakePipeExecutor struct {
	gotName string
	gotArgs []string
}

func (f *fakePipeExecutor) CommandContext(_ context.Context, name string, args ...string) *exec.Cmd {
	f.gotName = name
	f.gotArgs = append([]string(nil), args...)
	return exec.Command("sh", "-c", "cat >/dev/null")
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
