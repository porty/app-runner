package serialconsole

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

const (
	// defaultLogBytes bounds one serial log file. A file that would grow past
	// it is rotated, so a guest stuck in a boot loop or flooding its console
	// cannot fill the state directory that also holds VM and network state.
	defaultLogBytes = 16 << 20
	// keptLogs is how many earlier logs are kept beside the current one, as
	// LOG.1 (newest) to LOG.N. Provisioning power-cycles a machine several
	// times, so one earlier run often would not reach a failed boot.
	keptLogs = 3
	// logQueueChunks bounds output waiting to be written. A stalled disk
	// then costs log output rather than stalling the live console.
	logQueueChunks = 256
)

// logFile appends a VM's serial output to disk so it survives App Runner
// restarts. It is strictly best effort: writes happen on a background
// goroutine, output is dropped from the log while the disk falls behind,
// and a file that cannot be written is reported once and then abandoned, so
// the log never blocks or breaks the console itself.
type logFile struct {
	path     string
	maxBytes int64

	mu      sync.Mutex
	queue   chan []byte
	closed  bool
	dropped int64 // bytes dropped and not yet noted in the log; guarded by mu
	done    chan struct{}
}

// openLog opens path for appending. A new run (rotate) first shifts the
// earlier logs to path.1 ... path.N, discarding the oldest, and starts an
// empty file; resuming an existing run appends. It returns nil when path is
// empty or the file cannot be opened.
func openLog(path string, rotate bool) *logFile {
	return openLogLimited(path, rotate, defaultLogBytes)
}

func openLogLimited(path string, rotate bool, maxBytes int64) *logFile {
	if path == "" {
		return nil
	}
	file, size, err := openLogFile(path, rotate)
	if err != nil {
		slog.Warn("serial console log unavailable; output is still captured in memory", "path", path, "error", err)
		return nil
	}
	l := &logFile{path: path, maxBytes: maxBytes, queue: make(chan []byte, logQueueChunks), done: make(chan struct{})}
	go l.run(file, size)
	return l
}

func openLogFile(path string, rotate bool) (*os.File, int64, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, 0, err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if rotate {
		if err := shiftLogs(path); err != nil {
			return nil, 0, err
		}
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	return file, info.Size(), nil
}

// shiftLogs moves path to path.1, path.1 to path.2, and so on, dropping the
// log beyond keptLogs.
func shiftLogs(path string) error {
	generation := func(index int) string {
		if index == 0 {
			return path
		}
		return path + "." + strconv.Itoa(index)
	}
	for index := keptLogs - 1; index >= 0; index-- {
		if err := os.Rename(generation(index), generation(index+1)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("keep previous serial log: %w", err)
		}
	}
	return nil
}

// Write queues a copy of contents for the log without waiting for the disk.
func (l *logFile) Write(contents []byte) {
	if l == nil || len(contents) == 0 {
		return
	}
	chunk := append([]byte(nil), contents...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.dropped > 0 {
		// Note the gap where it happened, after the output queued before it.
		marker := fmt.Appendf(nil, "\n[app-runner: %d bytes of serial output were not logged]\n", l.dropped)
		select {
		case l.queue <- marker:
			l.dropped = 0
		default:
			l.dropped += int64(len(chunk))
			return
		}
	}
	select {
	case l.queue <- chunk:
	default:
		if l.dropped == 0 {
			slog.Warn("serial console log is falling behind; dropping output from the log only", "path", l.path)
		}
		l.dropped += int64(len(chunk))
	}
}

// Close stops logging. Queued output is still written by the background
// goroutine, which then closes the file; Close itself does not wait for the
// disk.
func (l *logFile) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.closed = true
		close(l.queue)
	}
}

// wait blocks until the log has written its queued output and closed its
// file. It is for tests.
func (l *logFile) wait() {
	if l != nil {
		<-l.done
	}
}

func (l *logFile) run(file *os.File, size int64) {
	defer close(l.done)
	for chunk := range l.queue {
		if file == nil {
			continue
		}
		var err error
		if size > 0 && size+int64(len(chunk)) > l.maxBytes {
			_ = file.Close()
			file, size, err = openLogFile(l.path, true)
		}
		if err == nil {
			var written int
			written, err = file.Write(chunk)
			size += int64(written)
		}
		if err != nil {
			slog.Warn("stop writing serial console log; output is still captured in memory", "path", l.path, "error", err)
			if file != nil {
				_ = file.Close()
			}
			file = nil
		}
	}
	if file != nil {
		_ = file.Close()
	}
}
