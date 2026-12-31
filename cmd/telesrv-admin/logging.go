package main

import (
	"fmt"
	"log"
	"os"
	"strings"
)

var adminJournald bool

// initAdminLogging makes the admin panel's stdlib log lines compatible with
// systemd journald priority parsing. Only services whose stdout/stderr goes to
// journald get the syslog prefix and timestamp-less lines; Docker Compose and
// foreground runs keep the normal timestamped stdlib log format with a textual
// level token.
func initAdminLogging() {
	adminJournald = adminUsesJournald()
	if adminJournald {
		log.SetFlags(0)
		log.SetOutput(adminLogWriter{})
	}
}

func adminUsesJournald() bool {
	format := strings.TrimSpace(os.Getenv("TELESRV_LOG_FORMAT"))
	if format != "" {
		return strings.EqualFold(format, "journald")
	}
	return strings.TrimSpace(os.Getenv("JOURNAL_STREAM")) != ""
}

type adminLogWriter struct{}

func (adminLogWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && p[0] != '<' {
		if _, err := os.Stderr.Write([]byte("<6>INFO ")); err != nil {
			return 0, err
		}
	}
	return os.Stderr.Write(p)
}

func adminLogf(priority, level, format string, args ...any) {
	prefix := level + " "
	if adminJournald {
		prefix = "<" + priority + ">" + level + " "
	}
	log.Print(prefix + fmt.Sprintf(format, args...))
}

func logInfo(format string, args ...any) {
	adminLogf("6", "INFO", format, args...)
}

func logWarn(format string, args ...any) {
	adminLogf("4", "WARN", format, args...)
}

func logError(format string, args ...any) {
	adminLogf("3", "ERROR", format, args...)
}
