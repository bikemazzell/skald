package models

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func Fetch(ctx context.Context, c *http.Client, dir, group string, log io.Writer) error {
	files := inGroup(group)
	if len(files) == 0 {
		return fmt.Errorf("models: unknown group %q", group)
	}
	return fetchFiles(files, ctx, c, dir, log)
}

func fetchFiles(files []File, ctx context.Context, c *http.Client, dir string, log io.Writer) error {
	for _, f := range files {
		matches, err := matchesDownload(dir, f)
		if err != nil {
			return fmt.Errorf("models: verify %s: %w", f.Name, err)
		}
		if matches {
			continue
		}
		file := filepath.Join(dir, f.Group, f.Name)
		_, err = fmt.Fprintf(log, "fetch %s\n", f.Name)
		if err == nil {
			err = download(ctx, c, f, file+".part")
		}
		if err == nil {
			err = os.Rename(file+".part", file)
		}
		if err == nil && f.Contents != nil {
			err = errors.Join(extract(file, Path(dir, f), f), os.Remove(file))
		}
		if err != nil {
			return fmt.Errorf("models: %s: %w", f.Name, err)
		}
	}
	return nil
}

func matchesDownload(dir string, f File) (bool, error) {
	if !present(dir, f) {
		return false, nil
	}
	if f.Contents != nil {
		return true, nil
	}
	in, err := os.Open(Path(dir, f))
	if err != nil {
		return false, err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, in)
	return fmt.Sprintf("%x", hash.Sum(nil)) == f.SHA256, errors.Join(err, in.Close())
}

func download(ctx context.Context, c *http.Client, f File, part string) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("URL is not HTTPS: %s", f.URL)
	}
	client := *c
	client.CheckRedirect = checkRedirect
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	h := sha256.New()
	n, err := save(part, io.TeeReader(resp.Body, h))
	sum := fmt.Sprintf("%x", h.Sum(nil))
	if err == nil && (n != f.Size || sum != f.SHA256) {
		err = errors.Join(fmt.Errorf("want %d bytes with sha256 %s, got %d bytes with sha256 %s", f.Size, f.SHA256, n, sum), os.Remove(part))
	}
	return err
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	switch {
	case req.URL.Scheme != "https":
		return fmt.Errorf("redirect to a URL that is not HTTPS: %s", req.URL)
	case len(via) >= 10:
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

func save(p string, r io.Reader) (n int64, err error) {
	if err = os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return 0, err
	}
	out, err := os.Create(p)
	if err != nil {
		return 0, err
	}
	n, err = io.Copy(out, r)
	err = errors.Join(err, out.Close())
	if err != nil {
		err = errors.Join(err, os.Remove(p))
	}
	return n, err
}

func extract(archive, dst string, f File) (err error) {
	tmp := filepath.Join(filepath.Dir(dst), ".tmp-"+filepath.Base(dst))
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	if err = errors.Join(os.RemoveAll(tmp), os.MkdirAll(tmp, 0o755)); err != nil {
		return err
	}
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	tr := tar.NewReader(bzip2.NewReader(in))
	var hdr *tar.Header
	for hdr, err = tr.Next(); err == nil; hdr, err = tr.Next() {
		if err = unpack(hdr, tr, tmp); err != nil {
			return fmt.Errorf("%s: %w", hdr.Name, err)
		}
	}
	if err != io.EOF {
		return err
	}
	for name, size := range f.Contents {
		if !sizeIs(filepath.Join(tmp, name), size) {
			return fmt.Errorf("%s is missing or has the wrong size after extraction", name)
		}
	}
	return errors.Join(os.RemoveAll(dst), os.Rename(tmp, dst))
}

func unpack(hdr *tar.Header, r io.Reader, tmp string) error {
	name := filepath.Clean(hdr.Name)
	if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
		return errors.New("path leaves the extraction directory")
	}
	p := filepath.Join(tmp, name)
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(p, 0o755)
	case tar.TypeReg:
		_, err := save(p, r)
		return err
	default:
		return fmt.Errorf("unsupported entry type %d", hdr.Typeflag)
	}
}
