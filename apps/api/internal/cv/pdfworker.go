package cv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"
	"unicode/utf8"
)

// An uploaded PDF is read in a child process. The PDF library decompresses
// streams without a limit and recurses on nested arrays, and a stack overflow
// cannot be recovered from, so the work is bounded from outside: the child
// has a deadline, a memory ceiling and a small stack, and whatever a file
// does to it, the upload only gets an error.

// workerArg is the first argument that makes a binary read one PDF and exit.
const workerArg = "read-pdf"

// The worker's exit codes. The Go runtime's own fatal exit is 2.
const (
	workerRefused = 3 // the PDF could not be read; the reason is on stderr
	workerCostly  = 4 // the memory ceiling or the worker's own deadline
)

// One worker at a time, so the memory it may take is one ceiling plus what
// the watchdog's sampling lets through, which has to fit in the API
// container's limit next to the API itself.
const (
	workerMemory = 128 << 20
	workerStack  = 32 << 20
	maxPDFText   = 8 << 20
)

var (
	// ErrPDFTooCostly is a PDF that needs more time, memory or output than a
	// CV can.
	ErrPDFTooCostly = errors.New("this PDF takes more work to read than a CV should; export it again and upload the new file")
	// ErrPDFUnreadable is a PDF the reader stopped on without a reason to give.
	ErrPDFUnreadable = errors.New("this PDF could not be read")
	// ErrPDFBusy is an upload that waited its whole deadline for other PDFs.
	ErrPDFBusy = errors.New("other PDFs are being read; upload this one again in a moment")
	// ErrPDFWorker is a worker that could not be started: a fault of the
	// server, not of the file.
	ErrPDFWorker = errors.New("the PDF reader could not be started")
)

var (
	pdfWorker   []string // the worker's command; nil reads in this process
	pdfDeadline = 10 * time.Second
	workerSlots = make(chan struct{}, 1)
)

// IsPDFWorker reports whether a process started with args is the PDF worker.
func IsPDFWorker(args []string) bool {
	return len(args) > 1 && args[1] == workerArg
}

// UsePDFWorker makes ExtractUpload read PDFs in a child process of this
// binary, whose main must hand over to RunPDFWorker when IsPDFWorker says so.
func UsePDFWorker() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	UsePDFWorkerAt(exe)
	return nil
}

// UsePDFWorkerAt is UsePDFWorker for a worker in another binary; an empty
// path reads PDFs in this process again.
func UsePDFWorkerAt(exe string) {
	pdfWorker = nil
	if exe != "" {
		pdfWorker = []string{exe, workerArg}
	}
}

// RunPDFWorker reads one PDF from in, writes its text to out, and returns the
// process's exit code. It takes over the process's standard output.
func RunPDFWorker(in io.Reader, out, problems io.Writer) int {
	// The PDF library prints debugging lines to standard output, which is
	// where the text usually goes; they must not end up in a CV.
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return 1
	}
	os.Stdout = null
	debug.SetMaxStack(workerStack)
	go watchMemory()
	// The parent's deadline comes first; this one is for a parent that is gone.
	time.AfterFunc(pdfDeadline+5*time.Second, func() { os.Exit(workerCostly) })
	data, err := io.ReadAll(io.LimitReader(in, MaxUploadBytes+1))
	if err != nil || len(data) > MaxUploadBytes {
		fmt.Fprintln(problems, ErrPDFUnreadable)
		return workerRefused
	}
	text, err := extractPDF(data)
	if err != nil {
		fmt.Fprintln(problems, err)
		return workerRefused
	}
	if _, err := io.WriteString(out, text); err != nil {
		return 1
	}
	return 0
}

// watchMemory ends the process once it holds more memory than reading a CV
// needs.
func watchMemory() {
	sample := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	for {
		metrics.Read(sample)
		if sample[0].Value.Uint64()-sample[1].Value.Uint64() > workerMemory {
			os.Exit(workerCostly)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// workerCommand is the child that reads one PDF. Its environment is empty: it
// needs nothing from the server's, which holds secrets.
func workerCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, pdfWorker[0], pdfWorker[1:]...)
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	return cmd
}

// capped keeps the first max bytes written to it and notes that more came.
// The buffer is a field, not embedded: its ReadFrom would be used in place of
// Write, past the cap.
type capped struct {
	kept bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.kept.Len(); len(p) > room {
		c.over = true
		c.kept.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return c.kept.Write(p)
}

func (c *capped) String() string { return c.kept.String() }

func readPDFInWorker(ctx context.Context, data []byte) (string, error) {
	wait := time.NewTimer(pdfDeadline)
	defer wait.Stop()
	select {
	case workerSlots <- struct{}{}:
		defer func() { <-workerSlots }()
	case <-wait.C:
		return "", ErrPDFBusy
	case <-ctx.Done():
		return "", ctx.Err()
	}
	bounded, cancel := context.WithTimeout(ctx, pdfDeadline)
	defer cancel()
	text, problems := &capped{max: maxPDFText}, &capped{max: 1 << 10}
	cmd := workerCommand(bounded)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(data), text, problems
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case bounded.Err() != nil:
		return "", ErrPDFTooCostly
	case err == nil && text.over:
		return "", ErrPDFTooCostly
	case err == nil:
		return text.String(), nil
	case !errors.As(err, &exit):
		return "", fmt.Errorf("%w: %v", ErrPDFWorker, err)
	case exit.ExitCode() == workerCostly:
		return "", ErrPDFTooCostly
	case exit.ExitCode() == workerRefused:
		// The first line, and no more than the cap kept of it: a character
		// the cap cut through is dropped.
		reason, _, _ := strings.Cut(strings.TrimSpace(problems.String()), "\n")
		for cut := 0; problems.over && cut < utf8.UTFMax-1; cut++ {
			if r, size := utf8.DecodeLastRuneInString(reason); r != utf8.RuneError || size != 1 {
				break
			}
			reason = reason[:len(reason)-1]
		}
		if reason != "" {
			return "", errors.New(reason)
		}
	}
	return "", ErrPDFUnreadable
}

// ExtractUpload is ExtractText for a file someone uploaded: a PDF is read in
// the worker when one is in use, so a hostile file costs only its own upload.
func ExtractUpload(ctx context.Context, name string, data []byte) (text string, format string, err error) {
	if pdfWorker == nil {
		return ExtractText(name, data)
	}
	return extractText(name, data, func(data []byte) (string, error) { return readPDFInWorker(ctx, data) })
}
