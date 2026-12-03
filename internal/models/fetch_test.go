package models

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

type origin struct {
	*httptest.Server
	hits atomic.Int64
}

func newOrigin(t *testing.T, blobs map[string][]byte) *origin {
	t.Helper()
	o := new(origin)
	o.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.hits.Add(1)
		data, ok := blobs[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(o.Close)
	return o
}

func (o *origin) file(name string, data []byte) File {
	sum := sha256.Sum256(data)
	return File{Group: "stt", Name: name, URL: o.URL + "/" + name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

func archiveFile(t *testing.T, o *origin, name string, contents map[string]int64) File {
	t.Helper()
	data := fixture(t, name)
	f := o.file(name, data)
	f.Group, f.Contents = "tts", contents
	return f
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists (stat error: %v)", path, err)
	}
}

var (
	errLog   = errors.New("log write failed")
	errClose = errors.New("close of the body failed")
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errLog }

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

type closeFailing struct {
	io.Reader
}

func (closeFailing) Close() error { return errClose }

func memoryFile(name string, data []byte) File {
	sum := sha256.Sum256(data)
	return File{Group: "stt", Name: name, URL: "https://models.example/blob", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

func TestFetchWritesVerifiedFile(t *testing.T) {
	data := []byte("model bytes")
	o := newOrigin(t, map[string][]byte{"m.onnx": data})
	f := o.file("m.onnx", data)
	dir := t.TempDir()
	var log bytes.Buffer
	if err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, &log); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(Path(dir, f))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("the file holds %q, want %q", got, data)
	}
	if got := filesUnder(t, dir); !slices.Equal(got, []string{Path(dir, f)}) {
		t.Errorf("files under the model directory = %v, want only %v: no .part file remains", got, Path(dir, f))
	}
	if lines := log.String(); strings.Count(lines, "\n") != 1 || !strings.Contains(lines, f.Name) {
		t.Errorf("log = %q, want one line that names the file", lines)
	}
}

func TestFetchRejectsBadHash(t *testing.T) {
	data := []byte("model bytes")
	o := newOrigin(t, map[string][]byte{"m.onnx": data})
	f := o.file("m.onnx", data)
	f.SHA256 = strings.Repeat("0", 64)
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil {
		t.Fatal("fetch accepted a file whose hash does not match")
	}
	sum := sha256.Sum256(data)
	for _, want := range []string{f.SHA256, hex.EncodeToString(sum[:])} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	file := filepath.Join(dir, "stt", "m.onnx")
	assertAbsent(t, file)
	assertAbsent(t, file+".part")
}

func TestFetchSkipsMatching(t *testing.T) {
	plain := []byte("model bytes")
	o := newOrigin(t, map[string][]byte{"m.onnx": plain, "ok.tar.bz2": fixture(t, "ok.tar.bz2")})
	files := []File{
		o.file("m.onnx", plain),
		archiveFile(t, o, "ok.tar.bz2", map[string]int64{"a/b.txt": 5}),
	}
	dir := t.TempDir()
	var log bytes.Buffer
	if err := fetchFiles(files, context.Background(), o.Client(), dir, &log); err != nil {
		t.Fatal(err)
	}
	if hits := o.hits.Load(); hits != 2 {
		t.Fatalf("the first fetch made %d requests, want 2", hits)
	}
	log.Reset()
	if err := fetchFiles(files, context.Background(), o.Client(), dir, &log); err != nil {
		t.Fatal(err)
	}
	if hits := o.hits.Load() - 2; hits != 0 {
		t.Errorf("the second fetch made %d requests, want 0", hits)
	}
	if log.Len() != 0 {
		t.Errorf("the second fetch logged %q, want nothing", log.String())
	}
}

func TestFetchExtractsArchive(t *testing.T) {
	o := newOrigin(t, map[string][]byte{"ok.tar.bz2": fixture(t, "ok.tar.bz2")})
	f := archiveFile(t, o, "ok.tar.bz2", map[string]int64{"a/b.txt": 5})
	dir := t.TempDir()
	dst := Path(dir, f)
	if want := filepath.Join(dir, "tts", "ok"); dst != want {
		t.Fatalf("the archive extracts to %q, want %q", dst, want)
	}
	if err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "a", "b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Errorf("a/b.txt holds %q, want %q", got, "hello")
	}
	if present := present(dir, f); !present {
		t.Error("the extracted archive is still treated as missing")
	}
	want := []string{filepath.Join(dst, "a", "b.txt")}
	if got := filesUnder(t, dir); !slices.Equal(got, want) {
		t.Errorf("files under the model directory = %v, want %v: the archive file, its .part file and the temp directory are gone", got, want)
	}
}

func TestFetchArchiveIncompleteFails(t *testing.T) {
	o := newOrigin(t, map[string][]byte{"short.tar.bz2": fixture(t, "short.tar.bz2")})
	f := archiveFile(t, o, "short.tar.bz2", map[string]int64{"a/b.txt": 4, "a/c.txt": 2})
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "a/c.txt") {
		t.Fatalf("want an error that names the missing entry a/c.txt, got %v", err)
	}
	assertAbsent(t, Path(dir, f))
	assertAbsent(t, filepath.Join(dir, "tts", ".tmp-short"))
	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("the failed extraction left %v behind", got)
	}
}

func TestExtractRejectsTraversal(t *testing.T) {
	data := fixture(t, "evil.tar.bz2")
	o := newOrigin(t, map[string][]byte{"evil.tar.bz2": data})
	f := archiveFile(t, o, "evil.tar.bz2", map[string]int64{"escape.txt": 8})
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "leaves") || !strings.Contains(err.Error(), "../escape.txt") {
		t.Fatalf("want an error that names ../escape.txt and rejects the path, got %v", err)
	}
	assertAbsent(t, filepath.Join(dir, "tts", "escape.txt"))
	assertAbsent(t, filepath.Join(dir, "tts", ".tmp-evil"))
	assertAbsent(t, Path(dir, f))
	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("the rejected extraction left %v behind", got)
	}
}

func tarEntry(t *testing.T, hdr *tar.Header, body string) (*tar.Header, *tar.Reader) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	got, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	return got, tr
}

func TestUnpackRejectsEscape(t *testing.T) {
	for _, name := range []string{"../escape.txt", "..", "a/../../escape.txt", "/tmp/escape.txt"} {
		tmp := t.TempDir()
		hdr, r := tarEntry(t, &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: 1, Mode: 0o644}, "x")
		err := unpack(hdr, r, tmp)
		if err == nil || !strings.Contains(err.Error(), "leaves") {
			t.Errorf("unpack of %q: want an error that rejects the path, got %v", name, err)
		}
		if got := filesUnder(t, tmp); len(got) != 0 {
			t.Errorf("unpack of %q wrote %v", name, got)
		}
	}
}

func TestUnpackCreatesDirectoryEntry(t *testing.T) {
	tmp := t.TempDir()
	hdr, r := tarEntry(t, &tar.Header{Typeflag: tar.TypeDir, Name: "a/b/"}, "")
	if err := unpack(hdr, r, tmp); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(tmp, "a", "b")); err != nil || !info.IsDir() {
		t.Errorf("the directory entry was not created (stat error: %v)", err)
	}
}

func TestUnpackRejectsUnsupportedEntry(t *testing.T) {
	for _, flag := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeFifo} {
		tmp := t.TempDir()
		hdr, r := tarEntry(t, &tar.Header{Typeflag: flag, Name: "a/entry", Linkname: "../../etc"}, "")
		err := unpack(hdr, r, tmp)
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Errorf("unpack of entry type %d: want an unsupported-type error, got %v", flag, err)
		}
	}
}

func TestFetchReplacesIncompleteExtraction(t *testing.T) {
	o := newOrigin(t, map[string][]byte{"ok.tar.bz2": fixture(t, "ok.tar.bz2")})
	f := archiveFile(t, o, "ok.tar.bz2", map[string]int64{"a/b.txt": 5})
	dir := t.TempDir()
	dst := Path(dir, f)
	writeFile(t, filepath.Join(dst, "a", "stale.txt"), []byte("stale"))
	writeFile(t, filepath.Join(dir, "tts", ".tmp-ok", "junk.txt"), []byte("junk"))
	if err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dst, "a", "b.txt")}
	if got := filesUnder(t, dir); !slices.Equal(got, want) {
		t.Errorf("files under the model directory = %v, want %v", got, want)
	}
}

func TestFetchRequiresHTTPS(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("model bytes"))
	}))
	t.Cleanup(srv.Close)
	f := File{Group: "stt", Name: "m.onnx", URL: srv.URL + "/m.onnx", Size: 11, SHA256: strings.Repeat("0", 64)}
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), srv.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("want an error about HTTPS, got %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("the server got %d requests over plain HTTP", hits.Load())
	}
	assertAbsent(t, filepath.Join(dir, "stt", "m.onnx.part"))
}

func TestFetchRejectsStatus(t *testing.T) {
	o := newOrigin(t, map[string][]byte{})
	f := File{Group: "stt", Name: "m.onnx", URL: o.URL + "/m.onnx", Size: 11, SHA256: strings.Repeat("0", 64)}
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "models: m.onnx:") {
		t.Fatalf("want an error that names the status and the file, got %v", err)
	}
	assertAbsent(t, filepath.Join(dir, "stt", "m.onnx.part"))
}

func TestFetchRemovesPartAfterTruncatedBody(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("short"))
	}))
	t.Cleanup(srv.Close)
	f := File{Group: "stt", Name: "m.onnx", URL: srv.URL + "/m.onnx", Size: 100, SHA256: strings.Repeat("0", 64)}
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), srv.Client(), dir, io.Discard)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("want io.ErrUnexpectedEOF, got %v", err)
	}
	assertAbsent(t, filepath.Join(dir, "stt", "m.onnx.part"))
}

func TestFetchRejectsUnknownGroup(t *testing.T) {
	dir := t.TempDir()
	err := Fetch(context.Background(), http.DefaultClient, dir, "st", io.Discard)
	if err == nil || !strings.Contains(err.Error(), `"st"`) {
		t.Fatalf("want an error that names the group, got %v", err)
	}
	if got := Missing(dir, "st"); len(got) != 0 {
		t.Errorf("Missing for an unknown group = %v, want none", listNames(got))
	}
}

func TestFetchDownloadsGroup(t *testing.T) {
	plain := []byte("model bytes")
	o := newOrigin(t, map[string][]byte{"m.onnx": plain})
	stt := o.file("m.onnx", plain)
	tts := File{Group: "tts", Name: "absent.tar.bz2", URL: o.URL + "/absent.tar.bz2", Size: 1, SHA256: strings.Repeat("0", 64), Contents: map[string]int64{}}
	useManifest(t, []File{stt, tts})
	dir := t.TempDir()
	if got := listNames(Missing(dir, "stt")); !slices.Equal(got, []string{"m.onnx"}) {
		t.Errorf("Missing before the fetch = %v, want [m.onnx]", got)
	}
	if err := Fetch(context.Background(), o.Client(), dir, "stt", io.Discard); err != nil {
		t.Fatal(err)
	}
	if hits := o.hits.Load(); hits != 1 {
		t.Errorf("Fetch made %d requests, want 1: it must not touch the tts group", hits)
	}
	if got := Missing(dir, "stt"); len(got) != 0 {
		t.Errorf("Missing after the fetch = %v, want none", listNames(got))
	}
}

func TestFetchReturnsLogError(t *testing.T) {
	data := []byte("model bytes")
	o := newOrigin(t, map[string][]byte{"m.onnx": data})
	dir := t.TempDir()
	err := fetchFiles([]File{o.file("m.onnx", data)}, context.Background(), o.Client(), dir, failingWriter{})
	if !errors.Is(err, errLog) || !strings.Contains(err.Error(), "models: m.onnx:") {
		t.Fatalf("want the log error under the file name, got %v", err)
	}
	if hits := o.hits.Load(); hits != 0 {
		t.Errorf("the server got %d requests after the log write failed, want 0", hits)
	}
	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("the aborted fetch left %v behind", got)
	}
}

func TestFetchReturnsBodyCloseError(t *testing.T) {
	data := []byte("model bytes")
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: closeFailing{bytes.NewReader(data)}}, nil
	})}
	err := fetchFiles([]File{memoryFile("m.onnx", data)}, context.Background(), client, t.TempDir(), io.Discard)
	if !errors.Is(err, errClose) || !strings.Contains(err.Error(), "models: m.onnx:") {
		t.Fatalf("want the Close error of the body under the file name, got %v", err)
	}
}

func TestFetchNamesFileInTransportError(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	f := memoryFile("alias.onnx", []byte("model bytes"))
	f.URL = srv.URL + "/blob"
	err := fetchFiles([]File{f}, context.Background(), srv.Client(), t.TempDir(), io.Discard)
	if !errors.Is(err, syscall.ECONNREFUSED) || !strings.Contains(err.Error(), "models: alias.onnx:") {
		t.Fatalf("want a connection refused error under the file name, got %v", err)
	}
}

func TestFetchRequiresHTTPSAfterRedirect(t *testing.T) {
	data := []byte("model bytes")
	var plainHits atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		w.Write(data)
	}))
	t.Cleanup(plain.Close)
	o := new(origin)
	o.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(o.Close)
	f := o.file("m.onnx", data)
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("want an error about HTTPS, got %v", err)
	}
	if hits := plainHits.Load(); hits != 0 {
		t.Errorf("the plain server got %d requests, want 0", hits)
	}
	assertAbsent(t, Path(dir, f))
	assertAbsent(t, filepath.Join(dir, "stt", "m.onnx.part"))
}

func TestFetchStopsAfterTenRedirects(t *testing.T) {
	data := []byte("model bytes")
	var hits atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) > 20 {
			w.Write(data)
			return
		}
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	f := memoryFile("m.onnx", data)
	f.URL = srv.URL + "/m.onnx"
	err := fetchFiles([]File{f}, context.Background(), srv.Client(), t.TempDir(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Fatalf("want an error about the redirect limit, got %v", err)
	}
	if got := hits.Load(); got != 10 {
		t.Errorf("the server got %d requests, want 10", got)
	}
}

func TestFetchStopsAfterFailedArchiveDownload(t *testing.T) {
	o := newOrigin(t, map[string][]byte{"ok.tar.bz2": fixture(t, "ok.tar.bz2")})
	f := archiveFile(t, o, "ok.tar.bz2", map[string]int64{"a/b.txt": 5})
	want := f.SHA256
	f.SHA256 = strings.Repeat("0", 64)
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), f.SHA256) {
		t.Fatalf("want the hash error of the download, got %v", err)
	}
	assertAbsent(t, Path(dir, f))
}

func TestFetchRejectsCorruptArchive(t *testing.T) {
	garbage := []byte("these bytes are not a bzip2 stream")
	o := newOrigin(t, map[string][]byte{"bad.tar.bz2": garbage})
	f := o.file("bad.tar.bz2", garbage)
	f.Group, f.Contents = "tts", map[string]int64{"a/b.txt": 5}
	dir := t.TempDir()
	err := fetchFiles([]File{f}, context.Background(), o.Client(), dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "bzip2") || !strings.Contains(err.Error(), "models: bad.tar.bz2:") {
		t.Fatalf("want the bzip2 error under the file name, got %v", err)
	}
	assertAbsent(t, Path(dir, f))
	assertAbsent(t, filepath.Join(dir, "tts", ".tmp-bad"))
	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("the failed extraction left %v behind", got)
	}
}

func TestFetchRepairsSameSizeCorruption(t *testing.T) {
	data := []byte("verified")
	file := memoryFile("model.onnx", data)
	dir := t.TempDir()
	writeFile(t, Path(dir, file), []byte("damaged!"))
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	if err := fetchFiles([]File{file}, context.Background(), client, dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(Path(dir, file))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("repaired contents = %q, error = %v", got, err)
	}
}
