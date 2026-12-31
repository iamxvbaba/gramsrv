// Package systemdnotify sends sd_notify(3) state updates to systemd when the
// process was started from a unit with Type=notify. Outside systemd
// (NOTIFY_SOCKET unset, or a non-Unix platform) it is a no-op.
package systemdnotify

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Notify sends a raw sd_notify payload such as "READY=1" or "STOPPING=1".
// It returns an error when NOTIFY_SOCKET is set but malformed or unreachable;
// callers normally log that at debug level and continue serving.
func Notify(state string) error {
	socket := strings.TrimSpace(os.Getenv("NOTIFY_SOCKET"))
	if socket == "" {
		return nil
	}
	if strings.HasPrefix(socket, "@") {
		// Linux abstract namespace socket: represented as a leading NUL byte.
		socket = "\x00" + socket[1:]
	} else {
		if !filepath.IsAbs(socket) {
			return fmt.Errorf("NOTIFY_SOCKET %q is not absolute", socket)
		}
		socket = filepath.Clean(socket)
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("dial NOTIFY_SOCKET: %w", err)
	}
	defer func() { _ = conn.Close() }()
	payload := state
	if !strings.HasSuffix(payload, "\n") {
		payload += "\n"
	}
	if _, err := conn.Write([]byte(payload)); err != nil {
		return fmt.Errorf("write NOTIFY_SOCKET: %w", err)
	}
	return nil
}
