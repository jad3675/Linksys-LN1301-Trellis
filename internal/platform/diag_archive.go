package platform

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// WriteDiagArchive writes files as a gzipped tar, each under prefix/.
func WriteDiagArchive(w io.Writer, prefix string, files []DiagFile, mod time.Time) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		h := &tar.Header{
			Name:    path.Join(prefix, f.Name),
			Mode:    0o644,
			Size:    int64(len(f.Data)),
			ModTime: mod,
			Format:  tar.FormatPAX,
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// ReadDiagArchive reads a bundle written by WriteDiagArchive, refusing more
// than max bytes of content and any path that would escape the archive.
func ReadDiagArchive(r io.Reader, max int64) ([]DiagFile, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	var out []DiagFile
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(h.Name)
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return out, fmt.Errorf("bad path %q in bundle", h.Name)
		}
		total += h.Size
		if total > max {
			return out, fmt.Errorf("bundle larger than %d bytes", max)
		}
		b, err := io.ReadAll(io.LimitReader(tr, h.Size))
		if err != nil {
			return out, err
		}
		out = append(out, DiagFile{Name: name, Data: b})
	}
}
