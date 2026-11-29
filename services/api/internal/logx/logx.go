// Package logx adapts the Go standard library logger to the
// go-librespot Logger interface.
package logx

import (
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"io"
	"log"
	"os"
	"path/filepath"

	librespot "github.com/devgianlu/go-librespot"
)

type Level int

const (
	LevelError Level = iota
	LevelWarn
	LevelInfo
	LevelDebug
)

type Logger struct {
	level  Level
	prefix string
	fields map[string]any
	err    error
	std    *log.Logger
}

func New(level Level) *Logger {
	return NewWithWriter(level, os.Stderr)
}

// NewWithWriter is like New but writes to the given sink. Used in TUI
// mode to route logs to a file instead of stderr (stderr would scramble
// the alternate-screen Bubble Tea is rendering into).
func NewWithWriter(level Level, w io.Writer) *Logger {
	return &Logger{
		level: level,
		std:   log.New(w, "", log.LstdFlags),
	}
}

// LogFilePath returns the default log file location: <user-config>/laya/laya.log.
func LogFilePath() (string, error) {
	return LogFilePathFor(appdir.Name)
}

// LogFilePathFor returns the log file for an arbitrary app name —
// used by sibling binaries (e.g. "deemix") so each logs to its own
// directory.
func LogFilePathFor(app string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, app, app+".log"), nil
}

// OpenLogFile creates (or appends to) the default log file. Caller closes.
func OpenLogFile() (*os.File, string, error) {
	return OpenLogFileFor(appdir.Name)
}

// OpenLogFileFor opens the log file for a given app name (zotify, deemix).
func OpenLogFileFor(app string) (*os.File, string, error) {
	path, err := LogFilePathFor(app)
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, "", err
	}
	return f, path, nil
}

func (l *Logger) clone() *Logger {
	fields := make(map[string]any, len(l.fields)+1)
	for k, v := range l.fields {
		fields[k] = v
	}
	return &Logger{level: l.level, prefix: l.prefix, fields: fields, err: l.err, std: l.std}
}

func (l *Logger) WithField(key string, value any) librespot.Logger {
	n := l.clone()
	n.fields[key] = value
	return n
}

func (l *Logger) WithError(err error) librespot.Logger {
	n := l.clone()
	n.err = err
	return n
}

func (l *Logger) write(lvl Level, msg string) {
	if lvl > l.level {
		return
	}
	tag := levelTag(lvl)
	out := fmt.Sprintf("[%s] %s", tag, msg)
	for k, v := range l.fields {
		out += fmt.Sprintf(" %s=%v", k, v)
	}
	if l.err != nil {
		out += fmt.Sprintf(" err=%v", l.err)
	}
	l.std.Println(out)
}

func levelTag(l Level) string {
	switch l {
	case LevelError:
		return "ERR"
	case LevelWarn:
		return "WRN"
	case LevelInfo:
		return "INF"
	case LevelDebug:
		return "DBG"
	default:
		return "TRC"
	}
}

func (l *Logger) Tracef(f string, a ...any) { l.write(LevelDebug+1, fmt.Sprintf(f, a...)) }
func (l *Logger) Debugf(f string, a ...any) { l.write(LevelDebug, fmt.Sprintf(f, a...)) }
func (l *Logger) Infof(f string, a ...any)  { l.write(LevelInfo, fmt.Sprintf(f, a...)) }
func (l *Logger) Warnf(f string, a ...any)  { l.write(LevelWarn, fmt.Sprintf(f, a...)) }
func (l *Logger) Errorf(f string, a ...any) { l.write(LevelError, fmt.Sprintf(f, a...)) }

func (l *Logger) Trace(a ...any) { l.write(LevelDebug+1, fmt.Sprint(a...)) }
func (l *Logger) Debug(a ...any) { l.write(LevelDebug, fmt.Sprint(a...)) }
func (l *Logger) Info(a ...any)  { l.write(LevelInfo, fmt.Sprint(a...)) }
func (l *Logger) Warn(a ...any)  { l.write(LevelWarn, fmt.Sprint(a...)) }
func (l *Logger) Error(a ...any) { l.write(LevelError, fmt.Sprint(a...)) }
