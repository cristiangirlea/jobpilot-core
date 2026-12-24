package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/db/dbtest"
)

// The test binary is its own PDF worker, as the API binary is.
func TestMain(m *testing.M) {
	if cv.IsPDFWorker(os.Args) {
		os.Exit(cv.RunPDFWorker(os.Stdin, os.Stdout, os.Stderr))
	}
	if err := cv.UsePDFWorker(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(dbtest.Main(m))
}

func uploadRequest(t *testing.T, name string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(data)
	form.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/cvs", &body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	return request
}

// A PDF that would end the process reading it is refused as the uploader's
// file, and the server goes on answering.
func TestUploadOfAHostilePDFIsRefused(t *testing.T) {
	page := "<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox " + strings.Repeat("[", 4<<20) + " >>"
	var data bytes.Buffer
	data.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, object := range []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", page} {
		offsets = append(offsets, data.Len())
		fmt.Fprintf(&data, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := data.Len()
	data.WriteString("xref\n0 4\n0000000000 65535 f \n")
	for _, offset := range offsets {
		fmt.Fprintf(&data, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&data, "trailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)

	server := &Server{}
	for range 2 {
		response := httptest.NewRecorder()
		server.uploadCV(response, uploadRequest(t, "cv.pdf", data.Bytes()))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), cv.ErrPDFUnreadable.Error()) {
			t.Fatalf("status %d, body %s", response.Code, response.Body)
		}
	}
}

// What the reader says about a refused file is the uploader's to read.
func TestUploadOfAnUnreadablePDFSaysWhy(t *testing.T) {
	data := []byte("%PDF-1.4\nnot a PDF at all")
	_, _, want := cv.ExtractText("cv.pdf", data)
	response := httptest.NewRecorder()
	(&Server{}).uploadCV(response, uploadRequest(t, "cv.pdf", data))
	if want == nil || response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want.Error()) {
		t.Fatalf("status %d, body %s, want %v", response.Code, response.Body, want)
	}
}

// A reader that cannot be started is the server's fault, and the uploader is
// not told their file is wrong.
func TestUploadWhenTheReaderCannotStartIsAServerError(t *testing.T) {
	cv.UsePDFWorkerAt(t.TempDir() + "/no-such-binary")
	t.Cleanup(func() {
		if err := cv.UsePDFWorker(); err != nil {
			t.Fatal(err)
		}
	})
	response := httptest.NewRecorder()
	(&Server{}).uploadCV(response, uploadRequest(t, "cv.pdf", []byte("%PDF-1.4\nnot a PDF at all")))
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "PDF") {
		t.Fatalf("status %d, body %s", response.Code, response.Body)
	}
}

// An upload whose request has ended gets no answer and no error in the log's
// name: there is no one to tell.
func TestUploadWhoseRequestEndedIsNotAnswered(t *testing.T) {
	request := uploadRequest(t, "cv.pdf", []byte("%PDF-1.4\nnot a PDF at all"))
	ctx, cancel := context.WithCancel(request.Context())
	cancel()
	response := httptest.NewRecorder()
	(&Server{}).uploadCV(response, request.WithContext(ctx))
	if response.Body.Len() != 0 {
		t.Fatalf("status %d, body %s", response.Code, response.Body)
	}
}
