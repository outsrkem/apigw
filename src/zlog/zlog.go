// src/zlog/zlog.go
package zlog

import (
	"apigw/src/cfgtypes"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"

	"github.com/natefinch/lumberjack"
)

// ---------------- context keys ----------------
type loggerCtxKey struct{}
type requestIdCtxKey struct{}

type ctxValue struct {
	logger    *slog.Logger
	requestID string
}

type Logger struct {
	ctx  context.Context
	slog *slog.Logger
}

// FromCtx is the entry point for obtaining a Logger from a context.
// If ctx is nil, context.Background() is used.
// The logger is resolved in this order:
//  1. *ctxValue injected via NewCtxWithLogger
//  2. slog.Default()
//
// The request_id is resolved from ctxValue first, then from the ctx value
// set by NewCtxWithReqID. When a non-empty request_id is found it is attached
// to the logger via With("request_id", rid).
func FromCtx(ctx context.Context) *Logger {
	if ctx == nil {
		ctx = context.Background()
	}
	var rid string
	sl := slog.Default()
	if v, ok := ctx.Value(loggerCtxKey{}).(*ctxValue); ok && v != nil && v.logger != nil {
		sl = v.logger
		rid = v.requestID
	}
	if rid == "" {
		rid = RequestIDFromCtx(ctx)
	}
	if rid != "-" && rid != "" {
		sl = sl.With("request_id", rid)
	}
	return &Logger{ctx: ctx, slog: sl}
}

// NewCtxWithReqID returns a child context carrying the given request_id.
func NewCtxWithReqID(ctx context.Context, requestId string) context.Context {
	return context.WithValue(ctx, requestIdCtxKey{}, requestId)
}

// RequestIDFromCtx returns the request_id stored in ctx, or "-" if absent.
func RequestIDFromCtx(ctx context.Context) string {
	if ctx == nil {
		return "-"
	}
	rid, ok := ctx.Value(requestIdCtxKey{}).(string)
	if ok && rid != "" {
		return rid
	}
	return "-"
}

// NewCtxWithLogger injects both a *slog.Logger and a request_id into ctx.
//
// Deprecated: kept for backward compatibility; prefer NewCtxWithReqID.
func NewCtxWithLogger(ctx context.Context, l *slog.Logger, requestId string) context.Context {
	if l == nil {
		l = slog.Default()
	}
	return context.WithValue(ctx, loggerCtxKey{}, &ctxValue{
		logger:    l,
		requestID: requestId,
	})
}

// ---------------- Logger methods ----------------

// With returns a new Logger with the given key/value pairs pre-attached.
func (l *Logger) With(args ...any) *Logger {
	return &Logger{ctx: l.ctx, slog: l.slog.With(args...)}
}

// WithGroup returns a new Logger with the given group name.
func (l *Logger) WithGroup(name string) *Logger {
	return &Logger{ctx: l.ctx, slog: l.slog.WithGroup(name)}
}

// Slog exposes the underlying *slog.Logger.
func (l *Logger) Slog() *slog.Logger {
	return l.slog
}

// Ctx returns the context bound to the Logger.
func (l *Logger) Ctx() context.Context {
	return l.ctx
}

// IsDebug checks whether debug‑level logging is enabled
func (l *Logger) IsDebug() bool {
	return l.slog.Enabled(l.ctx, slog.LevelDebug)
}

// getCallerShort returns the caller's "file:line" at the given stack depth.
// skip: 0 = getCallerShort itself, 1 = its caller, and so on.
func getCallerShort(skip int) string {
	_, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "?:?"
	}
	return fmt.Sprintf("%s:%d", path.Base(file), line)
}

// Debug logs at DEBUG level. All arguments are concatenated into the message;
// error values are additionally collected as structured fields.
func (l *Logger) Debug(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelDebug) {
		return
	}
	// skip=2: Debug -> getCallerShort; two frames up is the business call site.
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	l.slog.Log(l.ctx, slog.LevelDebug, msg, kv...)
}

// Info logs at INFO level.
func (l *Logger) Info(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelInfo) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	l.slog.Log(l.ctx, slog.LevelInfo, msg, kv...)
}

// Warn logs at WARN level.
func (l *Logger) Warn(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelWarn) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	l.slog.Log(l.ctx, slog.LevelWarn, msg, kv...)
}

// Error logs at ERROR level.
func (l *Logger) Error(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelError) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	l.slog.Log(l.ctx, slog.LevelError, msg, kv...)
}

// logAny is retained only for backward compatibility; it is a no-op.
func (l *Logger) logAny(_ slog.Level, _ ...any) {}

// normalizeArgs folds all arguments into a single message using pure
// sequential concatenation. error values are additionally collected as
// structured fields named error_0, error_1, ... in encounter order.
//
// No key/value pairing is attempted: `Info("user login", "uid", 123)`
// produces the message "user login" + "uid" + "123" == "user loginuid123".
func normalizeArgs(args []any) (string, []any) {
	if len(args) == 0 {
		return "", nil
	}
	var sb strings.Builder
	var kv []any
	errIdx := 0
	for _, arg := range args {
		if err, ok := arg.(error); ok {
			kv = append(kv, fmt.Sprintf("error_%d", errIdx), err)
			errIdx++
			sb.WriteString(err.Error())
			continue
		}
		switch v := arg.(type) {
		case string:
			sb.WriteString(v)
		default:
			sb.WriteString(fmt.Sprint(v))
		}
	}
	return sb.String(), kv
}

// Debugf logs a pre-formatted message at DEBUG level.
func (l *Logger) Debugf(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelDebug) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	l.slog.Log(l.ctx, slog.LevelDebug, msg, "_caller", caller)
}

// Infof logs a pre-formatted message at INFO level.
func (l *Logger) Infof(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelInfo) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	l.slog.Log(l.ctx, slog.LevelInfo, msg, "_caller", caller)
}

// Warnf logs a pre-formatted message at WARN level.
func (l *Logger) Warnf(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelWarn) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	l.slog.Log(l.ctx, slog.LevelWarn, msg, "_caller", caller)
}

// Errorf logs a pre-formatted message at ERROR level.
func (l *Logger) Errorf(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelError) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	l.slog.Log(l.ctx, slog.LevelError, msg, "_caller", caller)
}

// formatLog is retained only for backward compatibility; it is a no-op.
func (l *Logger) formatLog(_ slog.Level, _ string, _ ...any) {}

// ---------------- package-level helpers (all delegate to FromCtx) ----------------

// Debug logs at DEBUG level using the logger resolved from ctx.
func Debug(ctx context.Context, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelDebug) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	lg.slog.Log(lg.ctx, slog.LevelDebug, msg, kv...)
}

// Info logs at INFO level using the logger resolved from ctx.
func Info(ctx context.Context, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelInfo) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	lg.slog.Log(lg.ctx, slog.LevelInfo, msg, kv...)
}

// Warn logs at WARN level using the logger resolved from ctx.
func Warn(ctx context.Context, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelWarn) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	lg.slog.Log(lg.ctx, slog.LevelWarn, msg, kv...)
}

// Error logs at ERROR level using the logger resolved from ctx.
func Error(ctx context.Context, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelError) {
		return
	}
	caller := getCallerShort(2)
	msg, kv := normalizeArgs(args)
	kv = append(kv, "_caller", caller)
	lg.slog.Log(lg.ctx, slog.LevelError, msg, kv...)
}

// Debugf logs a pre-formatted message at DEBUG level using ctx.
func Debugf(ctx context.Context, format string, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelDebug) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	lg.slog.Log(lg.ctx, slog.LevelDebug, msg, "_caller", caller)
}

// Infof logs a pre-formatted message at INFO level using ctx.
func Infof(ctx context.Context, format string, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelInfo) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	lg.slog.Log(lg.ctx, slog.LevelInfo, msg, "_caller", caller)
}

// Warnf logs a pre-formatted message at WARN level using ctx.
func Warnf(ctx context.Context, format string, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelWarn) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	lg.slog.Log(lg.ctx, slog.LevelWarn, msg, "_caller", caller)
}

// Errorf logs a pre-formatted message at ERROR level using ctx.
func Errorf(ctx context.Context, format string, args ...any) {
	lg := FromCtx(ctx)
	if !lg.slog.Enabled(lg.ctx, slog.LevelError) {
		return
	}
	caller := getCallerShort(2)
	msg := fmt.Sprintf(format, args...)
	lg.slog.Log(lg.ctx, slog.LevelError, msg, "_caller", caller)
}

// ---------------- custom TextHandler ----------------

var bufPool = sync.Pool{
	New: func() interface{} {
		return new(bytes.Buffer)
	},
}

// TextHandler is a slog.Handler that emits one line per record in the form:
//
//	[time] [request_id] [level  ] [file:line] message key=value ...
//
// request_id and _caller are rendered as dedicated columns; all other attrs
// are appended as key=value pairs after the message.
type TextHandler struct {
	w     io.Writer
	level slog.Level
	attrs []slog.Attr
	group string
	mu    *sync.Mutex
}

// NewTextHandler builds a TextHandler writing to w and filtering below level.
func NewTextHandler(w io.Writer, level slog.Level) *TextHandler {
	return &TextHandler{w: w, level: level, mu: &sync.Mutex{}}
}

// Enabled reports whether the handler accepts records at level l.
func (h *TextHandler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= h.level
}

// Handle formats a single record and writes it to the underlying writer.
func (h *TextHandler) Handle(ctx context.Context, r slog.Record) error {
	buf := bufPool.Get().(*bytes.Buffer)
	defer func() {
		buf.Reset()
		bufPool.Put(buf)
	}()
	asctime := r.Time.Format("2006-01-02 15:04:05 -0700")
	levelPad := fmt.Sprintf("%-7s", strings.ToLower(r.Level.String()))
	caller := "-"
	xRequestID := "-"
	var extra []string
	appendAttr := func(a slog.Attr) {
		key := a.Key
		if h.group != "" {
			key = h.group + "." + key
		}
		if key == "request_id" {
			if s := a.Value.String(); s != "" {
				xRequestID = s
			}
			return
		}
		if key == "_caller" {
			caller = a.Value.String()
			return
		}
		extra = append(extra, fmt.Sprintf("%s=%s", key, formatValue(a.Value)))
	}
	for _, a := range h.attrs {
		appendAttr(a)
	}
	r.Attrs(func(a slog.Attr) bool {
		appendAttr(a)
		return true
	})
	if xRequestID == "-" {
		xRequestID = RequestIDFromCtx(ctx)
	}
	extraStr := ""
	if len(extra) > 0 {
		extraStr = " " + strings.Join(extra, " ")
	}
	_, _ = fmt.Fprintf(buf,
		"[%s] [%s] [%s] [%s] %s%s\n",
		asctime, xRequestID, levelPad, caller, r.Message, extraStr,
	)
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.w.Write(buf.Bytes())
	return err
}

// WithAttrs returns a new handler with the given attributes pre-attached.
func (h *TextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	nh := &TextHandler{
		w:     h.w,
		level: h.level,
		group: h.group,
		mu:    h.mu,
	}
	nh.attrs = make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	nh.attrs = append(nh.attrs, h.attrs...)
	nh.attrs = append(nh.attrs, attrs...)
	return nh
}

// WithGroup returns a new handler with the given group name.
func (h *TextHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	nh := &TextHandler{
		w:     h.w,
		level: h.level,
		mu:    h.mu,
	}
	nh.attrs = make([]slog.Attr, len(h.attrs))
	copy(nh.attrs, h.attrs)
	if h.group != "" {
		nh.group = h.group + "." + name
	} else {
		nh.group = name
	}
	return nh
}

// ---------------- attr formatting ----------------

// formatValue renders a slog.Value as a plain string.
func formatValue(v slog.Value) string {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindGroup:
		parts := make([]string, 0, len(v.Group()))
		for _, a := range v.Group() {
			parts = append(parts, fmt.Sprintf("%s=%s", a.Key, formatValue(a.Value)))
		}
		return "{" + strings.Join(parts, " ") + "}"
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return err.Error()
		}
		return fmt.Sprintf("%v", v.Any())
	default:
		return v.String()
	}
}

// ---------------- initialization ----------------

// toSlogLevel maps a textual level name to a slog.Level.
func toSlogLevel(lev string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(lev)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// InitLogger configures the default slog logger from cfg and installs the
// custom TextHandler. When a log file is configured, lumberjack is used for
// rotation; otherwise output goes to stdout. The configured log level is
// applied to the handler.
func InitLogger(cfg *cfgtypes.Log) error {
	if cfg == nil {
		cfg = &cfgtypes.Log{}
	}
	var writers []io.Writer
	if cfg.Output.File.Name != "" {
		lj := &lumberjack.Logger{
			Filename:   cfg.Output.File.Name,
			MaxSize:    cfg.Output.File.MaxSize,
			MaxBackups: cfg.Output.File.MaxBackups,
			MaxAge:     cfg.Output.File.MaxAge,
			Compress:   cfg.Output.File.Compress,
			LocalTime:  true,
		}
		if fi, err := os.Stat(lj.Filename); err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("logger file stat failed: %w", err)
			}
		} else if fi.IsDir() {
			return fmt.Errorf("logger path is directory, not file: %s", lj.Filename)
		}
		writers = append(writers, lj)
		if cfg.Output.Stdout == "-" {
			writers = append(writers, os.Stdout)
		}
	} else {
		writers = append(writers, os.Stdout)
	}
	mw := io.MultiWriter(writers...)
	handler := NewTextHandler(mw, toSlogLevel(cfg.Level))
	slog.SetDefault(slog.New(handler))
	return nil
}
