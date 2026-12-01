package uc

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

type archiveWriter struct {
	gzip *gzip.Writer
	tar  *tar.Writer
}

func newArchiveWriter(out io.Writer) (*archiveWriter, error) {
	gz, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err != nil {
		return nil, fmt.Errorf("failed to start the archive: %w", err)
	}
	return &archiveWriter{gzip: gz, tar: tar.NewWriter(gz)}, nil
}

func (w *archiveWriter) addDirectory(ctx context.Context, archivePath string, dir string) error {
	return filepath.WalkDir(dir, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return fmt.Errorf("failed to read %s for the archive: %w", archivePath, walkErr)
		}

		relative, err := filepath.Rel(dir, filePath)
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("failed to read %s for the archive: %w", archivePath, err)
		}

		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(filePath); err != nil {
				return fmt.Errorf("failed to read %s for the archive: %w", archivePath, err)
			}
		}

		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return fmt.Errorf("failed to describe %s for the archive: %w", archivePath, err)
		}
		header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
		header.Name = path.Join(archivePath, filepath.ToSlash(relative))
		if info.IsDir() {
			header.Name += "/"
		}

		if err := w.tar.WriteHeader(header); err != nil {
			return fmt.Errorf("failed to write the archive: %w", err)
		}

		if !info.Mode().IsRegular() {
			return nil
		}

		return w.copyFile(filePath)
	})
}

func (w *archiveWriter) addFile(ctx context.Context, archivePath string, filePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	info, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("failed to read %s for the archive: %w", archivePath, err)
	}

	header := &tar.Header{Name: archivePath, Mode: 0o644, Size: info.Size(), ModTime: info.ModTime(), Typeflag: tar.TypeReg}
	if err := w.tar.WriteHeader(header); err != nil {
		return fmt.Errorf("failed to write the archive: %w", err)
	}

	return w.copyFile(filePath)
}

func (w *archiveWriter) copyFile(filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to read %s for the archive: %w", filePath, err)
	}
	defer func() { _ = file.Close() }()

	if _, err := io.Copy(w.tar, file); err != nil {
		return fmt.Errorf("failed to write the archive: %w", err)
	}

	return nil
}

func (w *archiveWriter) addJSON(name string, value any) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", name, err)
	}

	if err := w.tar.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		return fmt.Errorf("failed to write the archive: %w", err)
	}
	if _, err := w.tar.Write(content); err != nil {
		return fmt.Errorf("failed to write the archive: %w", err)
	}

	return nil
}

func (w *archiveWriter) close() error {
	if err := w.tar.Close(); err != nil {
		return fmt.Errorf("failed to finish the archive: %w", err)
	}
	if err := w.gzip.Close(); err != nil {
		return fmt.Errorf("failed to finish the archive: %w", err)
	}
	return nil
}
