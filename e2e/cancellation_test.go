package e2e_test

import (
	"context"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestPasswordPromptCancellationRestoresTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY signal test requires Unix")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("PTY test requires Python 3")
	}
	bin := buildCLI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, python, "-u", "-c", `
import os, pty, select, signal, sys, tempfile, termios, time

for action in ('ctrl-c', 'sigint', 'sigterm', 'enter'):
    with tempfile.TemporaryDirectory() as home:
        # Obtain the original terminal settings before the child changes them.
        master, slave = pty.openpty()
        original = termios.tcgetattr(slave)
        pid = os.fork()
        if pid == 0:
            os.close(master)
            os.setsid()
            import fcntl
            fcntl.ioctl(slave, termios.TIOCSCTTY, 0)
            for fd in (0, 1, 2):
                os.dup2(slave, fd)
            os.close(slave)
            os.chdir(home)
            env = {k: v for k, v in os.environ.items() if not k.startswith('FLINT_')}
            env.update(HOME=home, XDG_CONFIG_HOME=home)
            # The interactive child must not inherit a background runner's
            # ignored SIGINT. The CLI intentionally honors that disposition.
            signal.signal(signal.SIGINT, signal.SIG_DFL)
            os.execve(sys.argv[1], [sys.argv[1], 'auth', 'import'], env)
        # Linux can queue writes to the master before processing them on
        # the slave. Darwin processes input synchronously and needs the
        # parent's slave descriptor closed to observe a hangup.
        sync_input = sys.platform.startswith('linux') and action in ('sigint', 'sigterm')
        if not sync_input:
            os.close(slave)
            slave = None
        try:
            output = b''
            # The CLI publishes the prompt after disabling echo. Wait for
            # that event instead of polling terminal state against a clock.
            while b'Flint API key:' not in output:
                chunk = os.read(master, 4096)
                assert chunk, action + ' exited before the password prompt'
                output += chunk
            assert not termios.tcgetattr(master)[3] & termios.ECHO, 'prompt appeared before echo was off'
            if action in ('ctrl-c', 'enter'):
                os.write(master, b'synthetic-password' + (b'\x03' if action == 'ctrl-c' else b'\r'))
            else:
                if sync_input:
                    # Stop the reader so it cannot consume the password
                    # before the parent observes it in the input queue.
                    os.kill(pid, signal.SIGSTOP)
                    os.waitpid(pid, os.WUNTRACED)
                os.write(master, b'synthetic-password')
                if sync_input:
                    assert select.select([slave], [], [], 3)[0], 'password did not reach the prompt'
                    os.close(slave)
                    slave = None
                    os.kill(pid, signal.SIGCONT)
                os.kill(pid, signal.SIGINT if action == 'sigint' else signal.SIGTERM)
            deadline = time.monotonic() + 3
            while time.monotonic() < deadline:
                done, status = os.waitpid(pid, os.WNOHANG)
                if done:
                    pid = None
                    expected = 3 if action == 'enter' else 5
                    assert os.waitstatus_to_exitcode(status) == expected, (action, status)
                    break
                time.sleep(.02)
            else:
                raise AssertionError(action + ' did not stop the prompt')
            assert termios.tcgetattr(master) == original, action + ' did not restore terminal settings'
            while select.select([master], [], [], .05)[0]:
                try:
                    chunk = os.read(master, 4096)
                except OSError:
                    break
                if not chunk:
                    break
                output += chunk
            assert b'synthetic-password' not in output, 'password was echoed'
            print(action + ': exited promptly, terminal restored, password hidden')
        finally:
            if pid:
                os.kill(pid, signal.SIGKILL)
                os.waitpid(pid, 0)
            if slave is not None:
                os.close(slave)
            os.close(master)
`, bin)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("PTY test: %v\n%s", err, output)
	}
}
