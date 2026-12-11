package route

import (
	"apigw/src/zlog"
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"
)

// ---------------- Request header debug table output ----------------

const (
	maxHeaderKeyLen = 64      // max display width for a single key
	maxHeaderValLen = 80      // max display width for a single value (keeps the table narrow)
	maxHeaderTotal  = 8 << 10 // max total output size (8KB)
)

// logEscaper is reused to avoid constructing a Replacer on every call.
var logEscaper = strings.NewReplacer("\r", "\\r", "\n", "\\n")

// logRawHeaders prints all request headers at Debug level as an ASCII table.
// NOTE: it must be called before request_id is injected, so the [request_id]
// column of this log block is always "-".
func logRawHeaders(ctx context.Context, c *app.RequestContext) {
	klog := zlog.FromCtx(ctx)
	if !klog.IsDebug() {
		return
	}

	type kv struct{ k, v string }
	var rows []kv
	keyWidth := displayWidth("Header")
	valWidth := displayWidth("Value")

	c.Request.Header.VisitAll(func(k, v []byte) {
		key := truncateStr(string(k), maxHeaderKeyLen)
		val := truncateStr(escapeLogValue(v), maxHeaderValLen)
		if w := displayWidth(key); w > keyWidth {
			keyWidth = w
		}
		if w := displayWidth(val); w > valWidth {
			valWidth = w
		}
		rows = append(rows, kv{k: key, v: val})
	})

	if len(rows) == 0 {
		klog.Debugf("request headers: (empty)")
		return
	}

	var sb strings.Builder
	sb.WriteString("request headers:\n")
	writeBorder(&sb, keyWidth, valWidth)
	writeRow(&sb, "Header", "Value", keyWidth, valWidth)
	writeBorder(&sb, keyWidth, valWidth)

	for _, r := range rows {
		var rowSb strings.Builder
		writeRow(&rowSb, r.k, r.v, keyWidth, valWidth)
		if sb.Len()+rowSb.Len() > maxHeaderTotal {
			writeRow(&sb, "...(truncated)", "", keyWidth, valWidth)
			break
		}
		sb.WriteString(rowSb.String())
	}
	writeBorder(&sb, keyWidth, valWidth)

	klog.Debugf("%s", strings.TrimRight(sb.String(), "\n"))
}

// writeBorder writes a "+---+---+" separator line.
func writeBorder(sb *strings.Builder, keyWidth, valWidth int) {
	sb.WriteByte('+')
	sb.WriteString(strings.Repeat("-", keyWidth+2))
	sb.WriteByte('+')
	sb.WriteString(strings.Repeat("-", valWidth+2))
	sb.WriteString("+\n")
}

// writeRow writes a "| k | v |" row, aligned by display width.
func writeRow(sb *strings.Builder, k, v string, keyWidth, valWidth int) {
	sb.WriteString("| ")
	sb.WriteString(padRight(k, keyWidth))
	sb.WriteString(" | ")
	sb.WriteString(padRight(v, valWidth))
	sb.WriteString(" |\n")
}

// padRight pads s on the right with spaces up to the given display width.
func padRight(s string, width int) string {
	w := displayWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// runeWidth returns the display width of a single rune
// (CJK / full-width characters count as 2).
func runeWidth(r rune) int {
	if r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6)) {
		return 2
	}
	return 1
}

// displayWidth returns the display width of s.
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// escapeLogValue escapes CR/LF to prevent log injection.
func escapeLogValue(v []byte) string {
	if !bytes.ContainsAny(v, "\r\n") {
		return string(v)
	}
	return logEscaper.Replace(string(v))
}

// truncateStr truncates s by display width and appends an ellipsis if cut.
func truncateStr(s string, max int) string {
	if displayWidth(s) <= max {
		return s
	}
	var sb strings.Builder
	w := 0
	for _, r := range s {
		rw := runeWidth(r)
		if w+rw > max {
			sb.WriteString("…")
			break
		}
		sb.WriteRune(r)
		w += rw
	}
	return sb.String()
}

// ---------------- Middleware ----------------

// RequestId ensures every request has a request_id, injects it into the
// context, and echoes it back in the response header.
// The raw request headers are logged (at Debug level) before the request_id
// is generated, so that log block has request_id "-".
// It must be registered before RequestRecorder.
func RequestId() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		// 1. Log raw request headers first (Debug, table form).
		logRawHeaders(ctx, c)

		// 2. Read or generate the request_id.
		xRequestId := string(c.GetHeader("X-Request-Id"))
		generated := false
		if xRequestId == "" {
			xRequestId = strings.ReplaceAll(uuid.New().String(), "-", "")
			c.Request.Header.Set("X-Request-Id", xRequestId)
			generated = true
		}

		// 3. Inject request_id and build a logger carrying it.
		newCtx := zlog.NewCtxWithReqID(ctx, xRequestId)
		klog := zlog.FromCtx(newCtx)

		if generated {
			klog.Warnf("request id is empty, set new request id: %s", xRequestId)
		}
		klog.Infof("Accept the request. request id: [%s]", xRequestId)

		c.Set("xRequestId", xRequestId)
		c.Next(newCtx)

		// 4. Echo the request_id back in the response header.
		if c.Response.Header.Get("X-Request-Id") == "" {
			c.Response.Header.Set("X-Request-Id", xRequestId)
			klog.Debugf("Set X-Request-Id in response: %s", xRequestId)
		}
	}
}

// RequestRecorder records request latency and status code.
// It must be registered after RequestId so that ctx carries the request_id.
func RequestRecorder() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		c.Next(ctx)
		latency := time.Since(start)

		// Fallback: if ctx has no request_id, rebuild it from Keys in case
		// the middleware order was changed.
		logCtx := ctx
		if zlog.RequestIDFromCtx(ctx) == "-" {
			if id, ok := c.Get("xRequestId"); ok {
				if s, ok := id.(string); ok && s != "" {
					logCtx = zlog.NewCtxWithReqID(ctx, s)
				}
			}
		}
		klog := zlog.FromCtx(logCtx)
		klog.Infof("|%14v | %d |%7s %s", latency, c.Response.StatusCode(), string(c.Request.Method()), c.Request.URI().String())
	}
}
