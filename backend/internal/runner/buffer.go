package runner

import (
	"bytes"
	"fmt"
	"sync"
)

// Capture holds the bounded output captured from a single stream or test.
// When TotalBytes exceeds the configured cap, the head and tail bytes are kept
// and Truncated is set to true.
type Capture struct {
	Head         []byte
	Tail         []byte
	TotalBytes   int64
	DroppedBytes int64
	Truncated    bool
}

// Text returns the captured output as a single string, inserting a truncation
// marker between Head and Tail when bytes were dropped.
func (c Capture) Text() string {
	if !c.Truncated {
		var b bytes.Buffer
		b.Grow(len(c.Head) + len(c.Tail))
		b.Write(c.Head)
		b.Write(c.Tail)
		return b.String()
	}

	marker := fmt.Sprintf("\n... [truncated %d bytes] ...\n", c.DroppedBytes)
	var b bytes.Buffer
	b.Grow(len(c.Head) + len(marker) + len(c.Tail))
	b.Write(c.Head)
	b.WriteString(marker)
	b.Write(c.Tail)
	return b.String()
}

// BoundedBuffer implements a thread-safe io.Writer that retains at most maxBytes
// of input, preserving both the head and the tail of the stream.
type BoundedBuffer struct {
	mu      sync.Mutex
	headCap int
	tailCap int
	head    []byte
	tail    []byte
	tailPos int
	tailLen int
	total   int64
}

// NewBoundedBuffer returns a BoundedBuffer capped at maxBytes.
// Negative values are treated as zero (capture nothing, still count total bytes).
func NewBoundedBuffer(maxBytes int) *BoundedBuffer {
	if maxBytes < 0 {
		maxBytes = 0
	}
	headCap := maxBytes / 2
	tailCap := maxBytes - headCap
	return &BoundedBuffer{
		headCap: headCap,
		tailCap: tailCap,
	}
}

// Write appends p into the bounded head/tail storage. It always returns len(p), nil.
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	b.total += int64(n)
	remaining := p

	// Fill head first and never overwrite it.
	if len(b.head) < b.headCap && len(remaining) > 0 {
		need := b.headCap - len(b.head)
		if len(remaining) < need {
			need = len(remaining)
		}
		b.head = append(b.head, remaining[:need]...)
		remaining = remaining[need:]
	}

	if b.tailCap == 0 || len(remaining) == 0 {
		return n, nil
	}

	if b.tail == nil {
		b.tail = make([]byte, b.tailCap)
	}

	// If this single write is at least tailCap bytes, keep only its final tailCap bytes.
	if len(remaining) >= b.tailCap {
		copy(b.tail, remaining[len(remaining)-b.tailCap:])
		b.tailPos = 0
		b.tailLen = b.tailCap
		return n, nil
	}

	for len(remaining) > 0 {
		space := b.tailCap - b.tailPos
		if len(remaining) < space {
			space = len(remaining)
		}
		copy(b.tail[b.tailPos:], remaining[:space])
		b.tailPos = (b.tailPos + space) % b.tailCap
		if b.tailLen < b.tailCap {
			b.tailLen += space
			if b.tailLen > b.tailCap {
				b.tailLen = b.tailCap
			}
		}
		remaining = remaining[space:]
	}

	return n, nil
}

// Snapshot returns a copy of the captured head/tail data and truncation metrics.
func (b *BoundedBuffer) Snapshot() Capture {
	b.mu.Lock()
	defer b.mu.Unlock()

	head := bytes.Clone(b.head)
	var tail []byte
	if b.tailLen > 0 {
		tail = make([]byte, b.tailLen)
		if b.tailLen < b.tailCap {
			copy(tail, b.tail[:b.tailLen])
		} else {
			first := copy(tail, b.tail[b.tailPos:])
			copy(tail[first:], b.tail[:b.tailPos])
		}
	}

	kept := int64(len(head) + len(tail))
	dropped := b.total - kept
	return Capture{
		Head:         head,
		Tail:         tail,
		TotalBytes:   b.total,
		DroppedBytes: dropped,
		Truncated:    dropped > 0,
	}
}

// Line represents a single line streamed from stdout.
type Line struct {
	Text      string
	Truncated bool
}

// lineWriter writes every byte to buf while also streaming lines to onLine
// without bufio.Scanner's token limit. Individual lines are bounded to maxLineBytes.
type lineWriter struct {
	mu           sync.Mutex
	buf          *BoundedBuffer
	maxLineBytes int
	onLine       func(Line)
	line         []byte
	truncated    bool
}

func newLineWriter(buf *BoundedBuffer, maxLineBytes int, onLine func(Line)) *lineWriter {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	return &lineWriter{
		buf:          buf,
		maxLineBytes: maxLineBytes,
		onLine:       onLine,
	}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	if _, err := w.buf.Write(p); err != nil {
		return 0, err
	}
	if w.onLine == nil {
		return len(p), nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	remaining := p
	for len(remaining) > 0 {
		idx := bytes.IndexByte(remaining, '\n')
		if idx < 0 {
			w.appendFragment(remaining)
			break
		}
		w.appendFragment(remaining[:idx])
		w.emitLocked()
		remaining = remaining[idx+1:]
	}
	return len(p), nil
}

// Flush emits a trailing partial line that did not end with a newline.
func (w *lineWriter) Flush() {
	if w.onLine == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.line) > 0 || w.truncated {
		w.emitLocked()
	}
}

func (w *lineWriter) appendFragment(chunk []byte) {
	if len(chunk) == 0 || w.truncated {
		return
	}
	space := w.maxLineBytes - len(w.line)
	if len(chunk) <= space {
		w.line = append(w.line, chunk...)
		return
	}
	w.line = append(w.line, chunk[:space]...)
	w.truncated = true
}

func (w *lineWriter) emitLocked() {
	text := w.line
	if !w.truncated && len(text) > 0 && text[len(text)-1] == '\r' {
		text = text[:len(text)-1]
	}
	out := Line{
		Text:      string(text),
		Truncated: w.truncated,
	}
	w.line = w.line[:0]
	w.truncated = false
	w.onLine(out)
}
