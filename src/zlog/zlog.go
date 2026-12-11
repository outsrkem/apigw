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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/natefinch/lumberjack"
)

// ---------------- context keys ----------------

type loggerCtxKey struct{}
type requestIdCtxKey struct{}

// ctxValue carries a pre-built logger and its request_id.
// Kept for backward compatibility with NewCtxWithLogger.
type ctxValue struct {
	logger    *slog.Logger
	requestID string
}

// Logger wraps a *slog.Logger bound to a context.
type Logger struct {
	ctx  context.Context
	slog *slog.Logger
}

// FromCtx resolves a Logger from ctx.
//
// Resolution order for the logger:
//  1. *ctxValue injected via NewCtxWithLogger (deprecated path)
//  2. slog.Default()
//
// Resolution order for the request_id:
//  1. the request_id stored in ctxValue
//  2. the request_id stored via NewCtxWithReqID
//
// When a non-empty request_id is found, it is attached as With("request_id", rid).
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

// ---------------- detached (goroutine-safe) contexts ----------------

// SafeCtx builds a goroutine-safe context detached from the HTTP request
// lifecycle while preserving the request_id.
//
// Rationale:
//   - It derives from context.Background(), so cancelling the original HTTP
//     request will NOT cancel background goroutines attached to this ctx.
//   - It reuses requestIdCtxKey{}, so NewCtxWithReqID / RequestIDFromCtx /
//     TextHandler keep resolving the request_id correctly.
//   - If the source ctx carries no request_id, it returns context.Background()
//     directly (no "-" pollution).
func SafeCtx(httpCtx context.Context) context.Context {
	rid := RequestIDFromCtx(httpCtx)
	if rid == "" || rid == "-" {
		return context.Background()
	}
	return NewCtxWithReqID(context.Background(), rid)
}

// SafeCtxWithTimeout is like SafeCtx but also applies a timeout and returns a
// cancel func. The caller is responsible for calling cancel to release the
// underlying timer.
func SafeCtxWithTimeout(httpCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := SafeCtx(httpCtx)
	if timeout > 0 {
		return context.WithTimeout(base, timeout)
	}
	return context.WithCancel(base)
}

// SafeCtxWithValues is like SafeCtx but additionally injects the provided
// key/value pairs (odd trailing element is ignored).
func SafeCtxWithValues(httpCtx context.Context, pairs ...any) context.Context {
	base := SafeCtx(httpCtx)
	for i := 0; i+1 < len(pairs); i += 2 {
		base = context.WithValue(base, pairs[i], pairs[i+1])
	}
	return base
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
func (l *Logger) Slog() *slog.Logger { return l.slog }

// Ctx returns the context bound to the Logger.
func (l *Logger) Ctx() context.Context { return l.ctx }

// IsDebug reports whether debug-level logging is enabled.
func (l *Logger) IsDebug() bool {
	return l.slog.Enabled(l.ctx, slog.LevelDebug)
}

// getCallerShort returns "file:line" at the given stack depth.
// skip: 0 = getCallerShort itself, 1 = its caller, and so on.
func getCallerShort(skip int) string {
	_, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "?:?"
	}
	return path.Base(file) + ":" + strconv.Itoa(line)
}

// logAt is the shared implementation for all leveled log methods.
// skip is the number of stack frames above the public method (2 means the
// caller of Debug/Info/etc.).
func (l *Logger) logAt(level slog.Level, msg string, kv []any, skip int) {
	if !l.slog.Enabled(l.ctx, level) {
		return
	}
	kv = append(kv, "_caller", getCallerShort(skip+1))
	l.slog.Log(l.ctx, level, msg, kv...)
}

// Debug logs at DEBUG level; args are concatenated into the message and
// error values are collected as error_0, error_1, ...
func (l *Logger) Debug(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelDebug) {
		return
	}
	msg, kv := normalizeArgs(args)
	l.logAt(slog.LevelDebug, msg, kv, 2)
}

// Info logs at INFO level.
func (l *Logger) Info(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelInfo) {
		return
	}
	msg, kv := normalizeArgs(args)
	l.logAt(slog.LevelInfo, msg, kv, 2)
}

// Warn logs at WARN level.
func (l *Logger) Warn(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelWarn) {
		return
	}
	msg, kv := normalizeArgs(args)
	l.logAt(slog.LevelWarn, msg, kv, 2)
}

// Error logs at ERROR level.
func (l *Logger) Error(args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelError) {
		return
	}
	msg, kv := normalizeArgs(args)
	l.logAt(slog.LevelError, msg, kv, 2)
}

// normalizeArgs folds all args into a single message by pure sequential
// concatenation. error values are additionally collected as structured
// fields named error_0, error_1, ... in encounter order.
//
// No key/value pairing is attempted: Info("user login", "uid", 123)
// produces the message "user loginuid123".
func normalizeArgs(args []any) (string, []any) {
	if len(args) == 0 {
		return "", nil
	}
	var sb strings.Builder
	var kv []any
	errIdx := 0
	for _, arg := range args {
		if err, ok := arg.(error); ok {
			kv = append(kv, "error_"+strconv.Itoa(errIdx), err)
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
	l.logAt(slog.LevelDebug, fmt.Sprintf(format, args...), nil, 2)
}

// Infof logs a pre-formatted message at INFO level.
func (l *Logger) Infof(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelInfo) {
		return
	}
	l.logAt(slog.LevelInfo, fmt.Sprintf(format, args...), nil, 2)
}

// Warnf logs a pre-formatted message at WARN level.
func (l *Logger) Warnf(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelWarn) {
		return
	}
	l.logAt(slog.LevelWarn, fmt.Sprintf(format, args...), nil, 2)
}

// Errorf logs a pre-formatted message at ERROR level.
func (l *Logger) Errorf(format string, args ...any) {
	if !l.slog.Enabled(l.ctx, slog.LevelError) {
		return
	}
	l.logAt(slog.LevelError, fmt.Sprintf(format, args...), nil, 2)
}

// ---------------- package-level helpers ----------------
// All helpers delegate to FromCtx; the public API stays unchanged.

// Debug logs at DEBUG level using the logger resolved from ctx.
func Debug(ctx context.Context, args ...any) {
	FromCtx(ctx).Debug(args...)
}

// Info logs at INFO level using the logger resolved from ctx.
func Info(ctx context.Context, args ...any) {
	FromCtx(ctx).Info(args...)
}

// Warn logs at WARN level using the logger resolved from ctx.
func Warn(ctx context.Context, args ...any) {
	FromCtx(ctx).Warn(args...)
}

// Error logs at ERROR level using the logger resolved from ctx.
func Error(ctx context.Context, args ...any) {
	FromCtx(ctx).Error(args...)
}

// Debugf logs a pre-formatted message at DEBUG level using ctx.
func Debugf(ctx context.Context, format string, args ...any) {
	FromCtx(ctx).Debugf(format, args...)
}

// Infof logs a pre-formatted message at INFO level using ctx.
func Infof(ctx context.Context, format string, args ...any) {
	FromCtx(ctx).Infof(format, args...)
}

// Warnf logs a pre-formatted message at WARN level using ctx.
func Warnf(ctx context.Context, format string, args ...any) {
	FromCtx(ctx).Warnf(format, args...)
}

// Errorf logs a pre-formatted message at ERROR level using ctx.
func Errorf(ctx context.Context, format string, args ...any) {
	FromCtx(ctx).Errorf(format, args...)
}

// ---------------- custom TextHandler ----------------

var bufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// TextHandler is a slog.Handler emitting one line per record:
//
//	[time] [request_id] [level  ] [file:line] message key=value ...
//
// request_id and _caller are rendered as dedicated columns; other attrs are
// appended as key=value pairs after the message.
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
		switch key {
		case "request_id":
			if s := a.Value.String(); s != "" {
				xRequestID = s
			}
			return
		case "_caller":
			caller = a.Value.String()
			return
		}
		extra = append(extra, key+"="+formatValue(a.Value))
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

	// Render message and extra attrs into the pooled buffer, then prepend
	// the fixed columns to avoid building an intermediate string.
	fmt.Fprintf(buf, "[%s] [%s] [%s] [%s] %s", asctime, xRequestID, levelPad, caller, r.Message)
	for _, e := range extra {
		buf.WriteByte(' ')
		buf.WriteString(e)
	}
	buf.WriteByte('\n')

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
			parts = append(parts, a.Key+"="+formatValue(a.Value))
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
// rotation; otherwise output goes to stdout. The configured level is applied
// to the handler.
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
