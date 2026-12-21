package utils

import (
	"log/slog"
	"runtime"
	"strconv"
	"strings"
)

const maxStackFrames = 32

func StackTrace() string {
	pcs := make([]uintptr, maxStackFrames)
	n := runtime.Callers(2, pcs)
	if n == 0 {
		return ""
	}
	var b strings.Builder
	frames := runtime.CallersFrames(pcs[:n])
	for i := 0; ; i++ {
		frame, more := frames.Next()
		b.WriteString("\nframe ")
		b.WriteString(strconv.Itoa(i))
		b.WriteString(":[file:")
		b.WriteString(trimFilePath(frame.File))
		b.WriteString(",line:")
		b.WriteString(strconv.Itoa(frame.Line))
		b.WriteString(",func:")
		b.WriteString(frame.Function)
		b.WriteString("]")
		if !more {
			break
		}
	}
	if n == maxStackFrames {
		b.WriteString("\n...(truncated)")
	}
	return b.String()
}

func trimFilePath(file string) string {
	if file == "" {
		return "?"
	}
	last := strings.LastIndexByte(file, '/')
	if last <= 0 {
		return file
	}
	prev := strings.LastIndexByte(file[:last], '/')
	if prev < 0 {
		return file
	}
	return file[prev+1:]
}

func Recover(pfs ...func(e any, trace string)) {
	e := recover()
	if e != nil {
		stackTrace := StackTrace()
		if len(pfs) > 0 {
			for _, pf := range pfs {
				pf(e, stackTrace)
			}
		} else {
			slog.Error("panic recover", "err", e, "stackTrace", stackTrace)
		}
	}
}
