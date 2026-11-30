package serialconsole

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func closeLog(log *logFile) {
	log.Close()
	log.wait()
}

func TestLogFileKeepsEarlierRunsAndAppendsOnResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms", "vm-id", "serial.log")
	runs := []string{"run 1\n", "run 2\n", "run 3\n", "run 4\n", "run 5\n"}
	for _, run := range runs {
		log := openLog(path, true)
		if log == nil {
			t.Fatal("log was not opened")
		}
		log.Write([]byte(run[:3]))
		log.Write([]byte(run[3:]))
		closeLog(log)
	}
	if got := readFile(t, path); got != "run 5\n" {
		t.Fatalf("current log = %q", got)
	}
	for generation := 1; generation <= keptLogs; generation++ {
		if got, want := readFile(t, fmt.Sprintf("%s.%d", path, generation)), runs[len(runs)-1-generation]; got != want {
			t.Fatalf("log %d = %q, want %q", generation, got, want)
		}
	}
	if matches, _ := filepath.Glob(path + ".*"); len(matches) != keptLogs {
		t.Fatalf("kept %v, want %d earlier logs", matches, keptLogs)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("log permissions = %v, %v; want 0600", info.Mode().Perm(), err)
	}

	resumed := openLog(path, false)
	resumed.Write([]byte("after restart\n"))
	closeLog(resumed)
	if got := readFile(t, path); got != "run 5\nafter restart\n" {
		t.Fatalf("resumed log = %q", got)
	}
	if got := readFile(t, path+".1"); got != "run 4\n" {
		t.Fatalf("resuming rotated the log: previous = %q", got)
	}
	resumed.Write([]byte("after close\n"))
	if got := readFile(t, path); got != "run 5\nafter restart\n" {
		t.Fatalf("write after close reached the log: %q", got)
	}
}

func TestLogFileRotatesAtItsSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial.log")
	log := openLogLimited(path, true, 10)
	for _, chunk := range []string{"aaaa", "bbbb", "cccc", "dddd", "eeee"} {
		log.Write([]byte(chunk))
	}
	closeLog(log)
	if got := readFile(t, path); got != "eeee" {
		t.Fatalf("current log = %q", got)
	}
	if got := readFile(t, path+".1"); got != "ccccdddd" {
		t.Fatalf("rotated log = %q", got)
	}
	if got := readFile(t, path+".2"); got != "aaaabbbb" {
		t.Fatalf("oldest log = %q", got)
	}
}

func TestLogFileDropsOutputInsteadOfBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial.log")
	// Stand in for a stalled disk: a log whose writer has not started.
	log := &logFile{path: path, maxBytes: defaultLogBytes, queue: make(chan []byte, 2), done: make(chan struct{})}
	log.Write([]byte("kept "))
	log.Write([]byte("queued"))
	finished := make(chan struct{})
	go func() {
		log.Write([]byte("dropped"))
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("a write blocked on a full log queue")
	}
	file, size, err := openLogFile(path, true)
	if err != nil {
		t.Fatal(err)
	}
	go log.run(file, size)
	for deadline := time.Now().Add(time.Second); len(log.queue) > 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	log.Write([]byte("later"))
	closeLog(log)
	if got := readFile(t, path); got != "kept queued\n[app-runner: 7 bytes of serial output were not logged]\nlater" {
		t.Fatalf("log = %q", got)
	}
}

func TestLogFileFailuresAreIgnored(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	log := openLog(filepath.Join(blocker, "serial.log"), true)
	if log != nil {
		t.Fatal("a log was opened beneath a regular file")
	}
	log.Write([]byte("ignored"))
	closeLog(log)
	if openLog("", true) != nil {
		t.Fatal("an empty path opened a log")
	}

	path := filepath.Join(t.TempDir(), "serial.log")
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	broken := &logFile{path: path, maxBytes: defaultLogBytes, queue: make(chan []byte, 4), done: make(chan struct{})}
	go broken.run(file, 0) // writes to a read-only descriptor fail
	broken.Write([]byte("lost"))
	broken.Write([]byte("still lost"))
	closeLog(broken)
	if got := readFile(t, path); got != "" {
		t.Fatalf("failed log contains %q", got)
	}
}

func TestHubWritesSerialOutputToALogPerRun(t *testing.T) {
	socketPath, accepted := startFakeSerial(t)
	logPath := filepath.Join(t.TempDir(), "serial.log")
	hub := New(func(string) string { return socketPath }, func(string) string { return logPath })
	t.Cleanup(hub.Close)

	waitForLog := func(want string) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for {
			contents, _ := os.ReadFile(logPath)
			if string(contents) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("log = %q, want %q", contents, want)
			}
			time.Sleep(time.Millisecond)
		}
	}

	if err := hub.Start("vm"); err != nil {
		t.Fatal(err)
	}
	qemu := <-accepted
	_, _ = qemu.Write([]byte("boot one\n"))
	waitForLog("boot one\n")
	hub.Stop("vm")
	_ = qemu.Close()

	if err := hub.Resume("vm", nil); err != nil {
		t.Fatal(err)
	}
	qemu = <-accepted
	_, _ = qemu.Write([]byte("still boot one\n"))
	waitForLog("boot one\nstill boot one\n")
	hub.Stop("vm")
	_ = qemu.Close()

	if err := hub.Start("vm"); err != nil {
		t.Fatal(err)
	}
	qemu = <-accepted
	t.Cleanup(func() { _ = qemu.Close() })
	_, _ = qemu.Write([]byte("boot two\n"))
	waitForLog("boot two\n")
	if got := readFile(t, logPath+".1"); got != "boot one\nstill boot one\n" {
		t.Fatalf("previous run log = %q", got)
	}
}

func TestHubConsoleWorksWhenTheLogCannotBeOpened(t *testing.T) {
	socketPath, accepted := startFakeSerial(t)
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	hub := New(func(string) string { return socketPath }, func(string) string { return filepath.Join(blocker, "serial.log") })
	t.Cleanup(hub.Close)
	if err := hub.Start("vm"); err != nil {
		t.Fatalf("an unusable log blocked the console: %v", err)
	}
	qemu := <-accepted
	t.Cleanup(func() { _ = qemu.Close() })
	if _, err := qemu.Write([]byte("booted\n")); err != nil {
		t.Fatal(err)
	}
	stream, err := hub.Attach("vm")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	output := make([]byte, len("booted\n"))
	if _, err := io.ReadFull(stream, output); err != nil {
		t.Fatal(err)
	}
	if string(output) != "booted\n" {
		t.Fatalf("console output = %q", output)
	}
}

func waitForFile(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		contents, _ := os.ReadFile(path)
		if string(contents) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q, want %q", filepath.Base(path), contents, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// Two starts whose QEMU never opened its serial socket must not rotate away
// the log of the run that is being investigated.
func TestHubFailedStartsKeepEarlierLogs(t *testing.T) {
	directory := t.TempDir()
	logPath := filepath.Join(directory, "serial.log")
	if err := os.WriteFile(logPath, []byte("the failing boot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hub := New(func(string) string { return filepath.Join(directory, "missing.sock") }, func(string) string { return logPath })
	hub.dialTimeout = 20 * time.Millisecond
	t.Cleanup(hub.Close)
	for range 2 {
		if err := hub.Start("vm"); err == nil {
			t.Fatal("a start without a serial socket succeeded")
		}
	}
	if got := readFile(t, logPath); got != "the failing boot\n" {
		t.Fatalf("log after failed starts = %q", got)
	}
	if matches, _ := filepath.Glob(logPath + ".*"); len(matches) != 0 {
		t.Fatalf("failed starts rotated the log: %v", matches)
	}
}

// A session resumed after an App Runner restart has no QEMU reaper. Once its
// process is gone the session must end, so the VM's next start begins a new
// log rather than appending to the old run's.
func TestHubEndsResumedSessionWhenItsProcessExits(t *testing.T) {
	socketPath, accepted := startFakeSerial(t)
	logPath := filepath.Join(t.TempDir(), "serial.log")
	hub := New(func(string) string { return socketPath }, func(string) string { return logPath })
	t.Cleanup(hub.Close)

	var mu sync.Mutex
	running := true
	alive := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return running
	}
	if err := hub.Resume("vm", alive); err != nil {
		t.Fatal(err)
	}
	qemu := <-accepted
	_, _ = qemu.Write([]byte("resumed run\n"))
	waitForFile(t, logPath, "resumed run\n")
	mu.Lock()
	running = false
	mu.Unlock()
	_ = qemu.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		hub.mu.Lock()
		_, found := hub.sessions["vm"]
		hub.mu.Unlock()
		if !found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the resumed session outlived its QEMU process")
		}
		time.Sleep(time.Millisecond)
	}

	if err := hub.Start("vm"); err != nil {
		t.Fatal(err)
	}
	qemu = <-accepted
	t.Cleanup(func() { _ = qemu.Close() })
	_, _ = qemu.Write([]byte("new run\n"))
	waitForFile(t, logPath, "new run\n")
	waitForFile(t, logPath+".1", "resumed run\n")
}

// Start always belongs to a newly launched QEMU process, so a session still
// held from an earlier process is replaced rather than reused.
func TestHubStartReplacesAStaleSession(t *testing.T) {
	socketPath, accepted := startFakeSerial(t)
	logPath := filepath.Join(t.TempDir(), "serial.log")
	hub := New(func(string) string { return socketPath }, func(string) string { return logPath })
	t.Cleanup(hub.Close)
	if err := hub.Resume("vm", nil); err != nil {
		t.Fatal(err)
	}
	old := <-accepted
	t.Cleanup(func() { _ = old.Close() })
	_, _ = old.Write([]byte("old process\n"))
	waitForFile(t, logPath, "old process\n")

	if err := hub.Start("vm"); err != nil {
		t.Fatal(err)
	}
	current := <-accepted
	t.Cleanup(func() { _ = current.Close() })
	_, _ = current.Write([]byte("new process\n"))
	waitForFile(t, logPath, "new process\n")
	waitForFile(t, logPath+".1", "old process\n")
}
