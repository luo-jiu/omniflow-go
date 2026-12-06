package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func dialCLIAuthorization(ctx context.Context) (net.Conn, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".omniflow")
	socket := filepath.Join(dir, "cli-authorization.sock")
	for _, path := range []string{dir, socket} {
		stat, err := os.Lstat(path)
		if err != nil {
			return nil, cliMessageError{key: "error.cliSession.unavailable"}
		}
		owner, ok := stat.Sys().(*syscall.Stat_t)
		private := ok && owner.Uid == uint32(os.Geteuid()) && stat.Mode().Perm()&0077 == 0
		if !private || path == dir && !stat.IsDir() || path == socket && stat.Mode().Type() != os.ModeSocket {
			return nil, cliMessageError{key: "error.cliSession.unavailable"}
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, cliMessageError{key: "error.cliSession.unavailable"}
	}
	return conn, nil
}
