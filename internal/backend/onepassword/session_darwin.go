//go:build darwin && cgo

package onepassword

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	op "github.com/1password/onepassword-sdk-go"
	"golang.org/x/sys/unix"

	"github.com/nema-im/tacet/internal/config"
)

// Share only the SDK client. Each tacet command retains its own short-lived
// vault, item and field caches. The SDK handles revocation by the desktop app.
const idleTimeout = 10 * time.Minute

type session struct {
	sid           int
	path, account string
}

func currentSession(account string) (session, error) {
	sid, err := unix.Getsid(0)
	if err != nil || sid <= 1 {
		return session{}, errors.New("no private process session")
	}
	// A short path fits sockaddr_un even with a long account or home name.
	// /private/tmp is sticky. Never use a caller-supplied socket directory.
	dir := fmt.Sprintf("/private/tmp/tacet-%d", os.Geteuid())
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return session{}, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return session{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0777 != 0700 || int(st.Uid) != os.Geteuid() {
		return session{}, fmt.Errorf("unsafe session directory %s", dir)
	}
	key := sha256.Sum256([]byte(account))
	return session{
		sid:     sid,
		path:    filepath.Join(dir, fmt.Sprintf("%d-%x.sock", sid, key[:16])),
		account: account,
	}, nil
}

// Check both ends of the connection before sending any data. File permissions
// alone would allow unrelated sessions of the same macOS user to connect.
func (s session) verify(c *net.UnixConn) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil || int(cred.Uid) != os.Geteuid() {
			return
		}
		pid, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if err != nil || pid <= 0 {
			return
		}
		sid, err := unix.Getsid(pid)
		ok = err == nil && sid == s.sid
	})
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("1Password session peer rejected")
	}
	return nil
}

func (s session) dial() (*net.UnixConn, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: s.path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := s.verify(c); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ECONNREFUSED)
}

// Serialize cold starts only. The child signals readiness before contacting
// 1Password so concurrent callers never start competing sign-ins.
func (s session) connect() (*net.UnixConn, error) {
	c, err := s.dial()
	if !absent(err) {
		return c, err
	}
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX); err != nil {
		return nil, err
	}
	c, err = s.dial()
	if !absent(err) {
		return c, err
	}
	if errors.Is(err, unix.ECONNREFUSED) {
		if fi, e := os.Lstat(s.path); e == nil && fi.Mode()&os.ModeSocket != 0 {
			if err := os.Remove(s.path); err != nil {
				return nil, err
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__op-session")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Do not retain the invoking command's environment or working directory.
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir(), "USER=" + os.Getenv("USER")}
	cmd.Stdin = strings.NewReader(s.account)
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer ready.Close()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer cmd.Process.Release()
	var signal [1]byte
	if _, err := io.ReadFull(ready, signal[:]); err != nil {
		return nil, fmt.Errorf("starting 1Password session: %w", err)
	}
	return s.dial()
}

// ServeSession runs in a separate process in the originating POSIX session.
func ServeSession(version string) error {
	return serveSession(func(account string) (api, error) {
		return newSDK(context.Background(), version, op.WithDesktopAppIntegration(account))
	})
}

func serveSession(signIn func(string) (api, error)) error {
	data, err := io.ReadAll(os.Stdin)
	if err != nil || len(data) == 0 {
		return errors.New("missing session account")
	}
	account := string(data)
	s, err := currentSession(account)
	if err != nil {
		return err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.path, Net: "unix"})
	if err != nil {
		return err
	}
	defer ln.Close()
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		return err
	}
	os.Stdout.Close()
	return s.serve(ln, idleTimeout, func() (api, error) { return signIn(account) })
}

func desktopClient(ctx context.Context, version, account string) (api, error) {
	if os.Getenv("TACET_OP_SESSION") != "off" {
		if s, err := currentSession(account); err == nil {
			return &sessionClient{session: s}, nil
		}
	}
	return newSDK(ctx, version, op.WithDesktopAppIntegration(account))
}

// Lock ends only this account's helper and never starts a new one.
func Lock() error {
	account := config.OPAccount()
	if account == "" {
		return errors.New("no 1Password desktop account configured")
	}
	s, err := currentSession(account)
	if err != nil {
		return err
	}
	c, err := s.dial()
	if absent(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = exchange(c, request{Account: account, Method: "lock"})
	return err
}
