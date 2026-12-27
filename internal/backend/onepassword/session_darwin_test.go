//go:build darwin && cgo

package onepassword

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Exercise the actual subprocess startup, socket and peer checks with a
// fresh in-memory vault per sign-in. Never open the desktop app in tests.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "__op-session" {
		err := serveSession(func(account string) (api, error) {
			if strings.HasPrefix(account, "deny-") {
				return nil, errors.New("approval declined")
			}
			return newFake(), nil
		})
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// A macOS CI runner may inherit launchd's session. Exercise the
	// same private session boundary as an interactive terminal.
	if sid, err := unix.Getsid(0); err == nil && sid <= 1 {
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testSession(t *testing.T, account string) session {
	t.Helper()
	t.Setenv("TACET_HOME", t.TempDir())
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")
	t.Setenv("TACET_OP_TOKEN_FILE", "")
	t.Setenv("TACET_OP_SESSION", "")
	t.Setenv("TACET_OP_ACCOUNT", account)
	s, err := currentSession(account)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Lock(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestSessionReuse(t *testing.T) {
	account := newID()
	s := testSession(t, account)
	if err := Lock(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(s.path); !os.IsNotExist(err) {
		t.Fatal("locking started a helper")
	}
	const path = "op://Shared/GitLab/credential"
	check := func(want string) {
		t.Helper()
		got, err := get(t, New("test"), path)
		if err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	check("glpat")
	if err := New("test").Set(t.Context(), ref(t, path), []byte("rotated")); err != nil {
		t.Fatal(err)
	}
	check("rotated")
	t.Run("different account", func(t *testing.T) {
		testSession(t, newID())
		got, err := get(t, New("test"), path)
		if err != nil || got != "glpat" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	check("rotated")
	if err := Lock(); err != nil {
		t.Fatal(err)
	}
	check("glpat")
}

func TestConcurrentSessionStart(t *testing.T) {
	testSession(t, newID())
	var group sync.WaitGroup
	for i := range 6 {
		path := fmt.Sprintf("op://Shared/new%d/key", i)
		r := ref(t, path)
		group.Go(func() {
			if err := New("test").Set(t.Context(), r, []byte("value")); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	b := New("test")
	for i := range 6 {
		if got, err := get(t, b, fmt.Sprintf("op://Shared/new%d/key", i)); err != nil || got != "value" {
			t.Errorf("missing item %d: %v", i, err)
		}
	}
}

func TestSessionDeclined(t *testing.T) {
	s := testSession(t, "deny-"+newID())
	b := New("test")
	for range 2 {
		if _, err := get(t, b, "op://Shared/GitLab/credential"); err == nil || !strings.Contains(err.Error(), "approval declined") {
			t.Fatalf("got %v", err)
		}
	}
	client := b.api.(*sessionClient)
	if client.failed == nil || client.path != s.path {
		t.Fatal("declined sign-in should stop further requests from this command")
	}
}

func TestSessionIsolation(t *testing.T) {
	if path := os.Getenv("TACET_TEST_PEER_PATH"); path != "" {
		c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := exchange(c, request{Method: "lock", Account: os.Getenv("TACET_OP_ACCOUNT")}); err == nil {
			t.Fatal("cross-session request accepted")
		}
		return
	}
	s := testSession(t, newID())
	if _, err := get(t, New("test"), "op://Shared/GitLab/credential"); err != nil {
		t.Fatal(err)
	}
	wrong := s
	wrong.sid++
	if c, err := wrong.dial(); err == nil {
		c.Close()
		t.Fatal("accepted a helper in a different session")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionIsolation$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(), "TACET_TEST_PEER_PATH="+s.path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c, err := s.dial()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestSessionIdleTimeout(t *testing.T) {
	s := testSession(t, newID())
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		defer ln.Close()
		done <- s.serve(ln, 200*time.Millisecond, func() (api, error) { return newFake(), nil })
	}()
	if _, err := get(t, New("test"), "op://Shared/GitLab/credential"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not expire")
	}
}

func TestSessionStaleSocket(t *testing.T) {
	s := testSession(t, newID())
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	if _, err := get(t, New("test"), "op://Shared/GitLab/credential"); err != nil {
		t.Fatal(err)
	}
	// A redirected client must not be able to act on a different account.
	c, err := s.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := exchange(c, request{Account: newID(), Method: "vaults"}); err == nil {
		t.Fatal("wrong account was accepted")
	}
}
