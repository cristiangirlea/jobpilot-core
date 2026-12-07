package cv

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The test binary is its own PDF worker, as the API binary is.
func TestMain(m *testing.M) {
	if IsPDFWorker(os.Args) {
		os.Exit(RunPDFWorker(os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func useTestWorker(t *testing.T) {
	t.Helper()
	if err := UsePDFWorker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pdfWorker = nil })
}

// assemblePDF writes the objects, numbered from 1 with the catalog first,
// behind a correct cross-reference table.
func assemblePDF(objects ...[]byte) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

// compressedPagePDF is a one-page PDF whose content stream is head followed
// by size copies of fill, compressed: a few kilobytes that unpack to size.
func compressedPagePDF(head string, fill byte, size int) []byte {
	var packed bytes.Buffer
	z, _ := zlib.NewWriterLevel(&packed, zlib.BestSpeed)
	z.Write([]byte(head))
	block := bytes.Repeat([]byte{fill}, 1<<20)
	for written := 0; written < size; written += len(block) {
		z.Write(block[:min(len(block), size-written)])
	}
	z.Close()
	return assemblePDF(
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << "+fixtureFonts()+" >> >> /Contents 4 0 R >>"),
		fmt.Appendf(nil, "<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", packed.Len(), packed.Bytes()),
	)
}

func TestWorkerReadsAPDFAsThisProcessDoes(t *testing.T) {
	var content strings.Builder
	wordLine(&content, 72, 700, "Invented", " ", "Person")
	wordLine(&content, 72, 680, "Backend", " ", "engineer")
	data := buildPDF(content.String())
	want, _, err := ExtractText("cv.pdf", data)
	if err != nil {
		t.Fatal(err)
	}
	useTestWorker(t)
	got, format, err := ExtractUpload(context.Background(), "cv.pdf", data)
	if err != nil || format != FormatPDF || got != want {
		t.Fatalf("ExtractUpload = %q, %q, %v; want %q", got, format, err, want)
	}
}

// Without a worker in use an upload is read in this process, and the other
// formats always are.
func TestExtractUploadWithoutAWorker(t *testing.T) {
	text, format, err := ExtractUpload(context.Background(), "cv.txt", []byte("Invented Person\nBackend engineer"))
	if err != nil || format != FormatText || !strings.Contains(text, "Backend engineer") {
		t.Fatalf("ExtractUpload = %q, %q, %v", text, format, err)
	}
	useTestWorker(t)
	text, format, err = ExtractUpload(context.Background(), "cv.md", []byte("# Invented Person"))
	if err != nil || format != FormatMarkdown || text == "" {
		t.Fatalf("ExtractUpload = %q, %q, %v", text, format, err)
	}
}

// Each of these ends this process when read in it, or holds it for as long as
// the file likes. Read in the worker, each costs one refused upload.
func TestHostilePDFCostsOnlyItsUpload(t *testing.T) {
	useTestWorker(t)
	nested := strings.Repeat("[", 4<<20)
	for name, tc := range map[string]struct {
		data []byte
		want error
	}{
		"arrays nested in a content stream": {compressedPagePDF("", '[', 20<<20), ErrPDFUnreadable},
		"arrays nested in an object": {assemblePDF(
			[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
			[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
			[]byte("<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox "+nested+" >>"),
		), ErrPDFUnreadable},
		"a string that unpacks past the memory ceiling": {compressedPagePDF("BT /F1 10 Tf (", 'a', 4*workerMemory), ErrPDFTooCostly},
	} {
		if len(tc.data) > MaxUploadBytes {
			t.Fatalf("%s: the fixture is %d bytes, more than an upload may be", name, len(tc.data))
		}
		start := time.Now()
		text, _, err := ExtractUpload(context.Background(), "cv.pdf", tc.data)
		if !errors.Is(err, tc.want) || text != "" {
			t.Errorf("%s: text of %d bytes, err = %v, want %v", name, len(text), err, tc.want)
		}
		if took := time.Since(start); took > pdfDeadline {
			t.Errorf("%s: took %v", name, took)
		}
	}
}

func TestWorkerDeadlineEndsASlowPDF(t *testing.T) {
	useTestWorker(t)
	previous := pdfDeadline
	pdfDeadline = 150 * time.Millisecond
	t.Cleanup(func() { pdfDeadline = previous })
	data := compressedPagePDF("", ' ', 1<<30)
	start := time.Now()
	_, _, err := ExtractUpload(context.Background(), "cv.pdf", data)
	if !errors.Is(err, ErrPDFTooCostly) {
		t.Fatalf("err = %v, want %v", err, ErrPDFTooCostly)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the deadline of %v was enforced after %v", pdfDeadline, took)
	}
}

// What the reader says about a file it refuses reaches the uploader in the
// same words as when this process reads it.
func TestWorkerPassesOnWhyAPDFWasRefused(t *testing.T) {
	data := []byte("%PDF-1.4\nnot a PDF at all")
	_, _, want := ExtractText("cv.pdf", data)
	if want == nil {
		t.Fatal("the fixture was read")
	}
	useTestWorker(t)
	_, _, err := ExtractUpload(context.Background(), "cv.pdf", data)
	if err == nil || err.Error() != want.Error() {
		t.Fatalf("err = %v, want %v", err, want)
	}
	_, _, err = ExtractUpload(context.Background(), "cv.pdf", buildPDF("BT ET"))
	if !errors.Is(err, ErrNoTextExtracted) {
		t.Fatalf("a PDF without text: err = %v, want %v", err, ErrNoTextExtracted)
	}
}

// The PDF library prints a debugging line when a dictionary's key is not a
// name. Printed by the worker, it must not become part of the text.
func TestWorkerKeepsTheLibrarysPrintingOutOfTheText(t *testing.T) {
	printing := "<< (k) 1 >> pop BT /F1 10 Tf 72 700 Td (Hidden) Tj ET"
	for name, data := range map[string][]byte{
		"alone":                 buildPDF(printing),
		"before an honest page": buildPDFPages(printing, "BT /F1 10 Tf 72 700 Td (Invented Person) Tj ET"),
	} {
		want, _, wantErr := ExtractText("cv.pdf", data)
		useTestWorker(t)
		got, _, err := ExtractUpload(context.Background(), "cv.pdf", data)
		pdfWorker = nil
		if got != want || !errors.Is(err, wantErr) || strings.Contains(got, "DEBUG") {
			t.Errorf("%s: worker gave %q, %v; this process gives %q, %v", name, got, err, want, wantErr)
		}
	}
}

// A long reason is passed on as its first line, cut to what the worker's
// parent keeps, and never in the middle of a character.
func TestWorkerCutsALongReason(t *testing.T) {
	data := []byte("%PDF-1.4\n" + "x" + strings.Repeat("é", 4<<10) + "\nstartxref\n0\n%%EOF\n")
	_, _, want := ExtractText("cv.pdf", data)
	useTestWorker(t)
	_, _, err := ExtractUpload(context.Background(), "cv.pdf", data)
	if want == nil || err == nil {
		t.Fatalf("this process: %v; the worker: %v", want, err)
	}
	reason := err.Error()
	// One byte short of the cap: the cap fell inside a character, which went.
	if len(reason) != 1<<10-1 {
		t.Fatalf("%d bytes kept of %d; the fixture is meant to be cut inside a character", len(reason), len(want.Error()))
	}
	if len(reason) > 1<<10 || !utf8.ValidString(reason) || !strings.HasPrefix(want.Error(), reason) {
		t.Fatalf("the worker's reason, %d bytes, is not the start of this process's:\n%q\n%q", len(reason), reason, want)
	}
}

// An upload waits its turn no longer than a PDF may take to read.
func TestUploadIsToldWhenTheReaderStaysBusy(t *testing.T) {
	useTestWorker(t)
	previous := pdfDeadline
	pdfDeadline = 50 * time.Millisecond
	t.Cleanup(func() { pdfDeadline = previous })
	workerSlots <- struct{}{}
	t.Cleanup(func() { <-workerSlots })
	_, _, err := ExtractUpload(context.Background(), "cv.pdf", buildPDF("BT ET"))
	if !errors.Is(err, ErrPDFBusy) {
		t.Fatalf("err = %v, want %v", err, ErrPDFBusy)
	}
}

func TestWorkerStartsWithAnEmptyEnvironment(t *testing.T) {
	useTestWorker(t)
	cmd := workerCommand(context.Background())
	if cmd.Env == nil || len(cmd.Env) != 0 {
		t.Fatalf("Env = %q, want it set and empty so the server's is not inherited", cmd.Env)
	}
	if len(cmd.Args) != 2 || !IsPDFWorker(cmd.Args) {
		t.Fatalf("Args = %q", cmd.Args)
	}
}

func TestWorkerThatCannotStartIsTheServersFault(t *testing.T) {
	pdfWorker = []string{t.TempDir() + "/no-such-binary", workerArg}
	t.Cleanup(func() { pdfWorker = nil })
	_, _, err := ExtractUpload(context.Background(), "cv.pdf", buildPDF("BT ET"))
	if !errors.Is(err, ErrPDFWorker) {
		t.Fatalf("err = %v, want %v", err, ErrPDFWorker)
	}
}

// Only so many PDFs are read at once; an upload whose request ends while it
// waits for its turn starts no worker.
func TestWaitingUploadStopsWithItsRequest(t *testing.T) {
	pdfWorker = []string{t.TempDir() + "/no-such-binary", workerArg}
	t.Cleanup(func() { pdfWorker = nil })
	for range cap(workerSlots) {
		workerSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range cap(workerSlots) {
			<-workerSlots
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, err := ExtractUpload(ctx, "cv.pdf", buildPDF("BT ET"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the request's own end", err)
	}
}

func TestCappedKeepsOnlyItsLimit(t *testing.T) {
	c := &capped{max: 5}
	for _, part := range []string{"abc", "defg", "h"} {
		if n, err := c.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", part, n, err)
		}
	}
	if c.String() != "abcde" || !c.over {
		t.Fatalf("kept %q, over = %v", c.String(), c.over)
	}
	// io.Copy, which the worker's output arrives through, prefers ReadFrom.
	if _, unbounded := any(c).(io.ReaderFrom); unbounded {
		t.Fatal("capped can be filled past its limit through ReadFrom")
	}
}
