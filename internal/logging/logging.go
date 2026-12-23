package logging

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

const modulePath = "github.com/iceking2nd/iptv-proxy"

// Setup configures the global logrus logger.
func Setup(level string) error {
	lvl, err := logrus.ParseLevel(strings.ToLower(strings.TrimSpace(level)))
	if err != nil {
		return fmt.Errorf("parse log level %q: %w", level, err)
	}
	logrus.SetLevel(lvl)
	logrus.SetFormatter(&logrus.TextFormatter{
		FullTimestamp:   true,
		TimestampFormat: time.RFC3339,
	})
	return nil
}

// WithFunc returns a logrus entry with a func field derived from the call stack.
// skip=0 refers to the caller of WithFunc.
func WithFunc(skip int) *logrus.Entry {
	pc, _, _, ok := runtime.Caller(skip + 1)
	if !ok {
		return logrus.WithField("func", "unknown")
	}
	fn := runtime.FuncForPC(pc)
	if fn == nil {
		return logrus.WithField("func", "unknown")
	}
	return logrus.WithField("func", formatFuncName(fn.Name(), modulePath))
}

func formatFuncName(raw, mod string) string {
	prefix := mod + "/"
	if !strings.HasPrefix(raw, prefix) {
		return strings.ReplaceAll(raw, "/", ".")
	}
	trimmed := strings.TrimPrefix(raw, prefix)
	slash := strings.LastIndex(trimmed, "/")
	var dir, fnPart string
	if slash < 0 {
		fnPart = trimmed
	} else {
		dir = strings.ReplaceAll(trimmed[:slash], "/", ".")
		fnPart = trimmed[slash+1:]
	}
	// fnPart is like "dhcp.(*Client).Run" or "packet.BuildIGMPv2Frame".
	if dot := strings.Index(fnPart, "."); dot >= 0 {
		pkg := fnPart[:dot]
		fnPart = fnPart[dot+1:]
		if dir != "" {
			dir = dir + "." + pkg
		} else {
			dir = pkg
		}
	}
	fnPart = strings.ReplaceAll(fnPart, "(*", "")
	fnPart = strings.ReplaceAll(fnPart, ")", "")
	if dir == "" {
		return fnPart
	}
	return dir + "." + fnPart
}
