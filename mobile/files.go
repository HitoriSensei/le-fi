package mobile

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"time"

	"le-fi/internal/core"
)

// source returns what to send and its size, -1 when unknown.
func source(files Files, archive bool) (int64, core.SourceProvider) {
	if archive {
		return -1, func() (io.ReadCloser, error) {
			pr, pw := io.Pipe()
			go func() {
				_ = pw.CloseWithError(writeTarGz(pw, files))
			}()
			return pr, nil
		}
	}
	size := int64(-1)
	if f, err := open(files, 0); err == nil {
		// Cloud files come through a pipe, and the size listed for them
		// can be wrong, which would break the download.
		if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
			size = info.Size()
		}
		f.Close()
	}
	return size, func() (io.ReadCloser, error) {
		return open(files, 0)
	}
}

func open(files Files, i int) (*os.File, error) {
	fd, err := files.Open(i)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), files.Path(i)), nil
}

func writeTarGz(w io.Writer, files Files) error {
	gzw := gzip.NewWriter(w)
	tw := tar.NewWriter(gzw)
	for i := 0; i < files.Len(); i++ {
		if err := writeTarEntry(tw, files, i); err != nil {
			return fmt.Errorf("%s: %w", files.Path(i), err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gzw.Close()
}

func writeTarEntry(tw *tar.Writer, files Files, i int) error {
	hdr := &tar.Header{Name: files.Path(i), ModTime: time.UnixMilli(files.ModTime(i))}
	if files.IsDir(i) {
		hdr.Typeflag = tar.TypeDir
		hdr.Name += "/"
		hdr.Mode = 0o755
		return tw.WriteHeader(hdr)
	}

	f, err := open(files, i)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr.Typeflag = tar.TypeReg
	hdr.Mode = 0o644
	hdr.Size = files.Size(i)
	// The file could have changed since it was picked. Cloud files come
	// through a pipe, so for them the listed size is all we have.
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		hdr.Size = info.Size()
	}
	if hdr.Size < 0 {
		return fmt.Errorf("size is unknown")
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.CopyN(tw, f, hdr.Size)
	return err
}
