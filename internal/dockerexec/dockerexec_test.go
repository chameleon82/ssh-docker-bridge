package dockerexec

import (
	"context"
	"os/exec"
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
