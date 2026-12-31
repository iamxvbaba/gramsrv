package systemdnotify

import (
	"net"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNotifyNoopWithoutSocket(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	if err := Notify("READY=1"); err != nil {
		t.Fatalf("Notify without socket: %v", err)
	}
}

func TestNotifyRejectsRelativeSocket(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "relative.sock")
	if err := Notify("READY=1"); err == nil {
		t.Fatal("Notify accepted a relative NOTIFY_SOCKET")
	}
}

func TestNotifySendsPayload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unixgram sockets are not available on Windows")
	}
	socketPath := filepath.Join(t.TempDir(), "notify.sock")
	listener, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socketPath, Net: "unixgram"})
	if err != nil {
		t.Fatalf("listen unixgram: %v", err)
	}
	defer listener.Close()
	t.Setenv("NOTIFY_SOCKET", socketPath)

	if err := Notify("READY=1"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := listener.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	buf := make([]byte, 64)
	n, _, err := listener.ReadFromUnix(buf)
	if err != nil {
		t.Fatalf("read notify payload: %v", err)
	}
	if got := string(buf[:n]); got != "READY=1\n" {
		t.Fatalf("payload = %q, want %q", got, "READY=1\n")
	}
}
