package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const maxUpload = 128 << 20
const maxText = 2 << 20
const maxArchive = 512 << 20

type FileInfo struct {
	Name      string    `json:"name"`
	Directory bool      `json:"directory"`
	Size      int64     `json:"size"`
	Mod       time.Time `json:"modified"`
}

// Paths in the API always use slash-separated, project-relative names.
func localPath(s string, allowRoot bool) (string, error) {
	if allowRoot && (s == "" || s == ".") {
		return ".", nil
	}
	if s == "" || strings.ContainsAny(s, "\\:\x00") || !fs.ValidPath(s) || s == "." {
		return "", errors.New("недопустимый путь")
	}
	local, err := filepath.Localize(s)
	if err != nil || !filepath.IsLocal(local) {
		return "", errors.New("недопустимый путь")
	}
	return local, nil
}
func (p *Project) root() (*os.Root, error) {
	p.mu.Lock()
	deleted := p.deleted
	p.mu.Unlock()
	if deleted {
		return nil, errors.New("проект недоступен")
	}
	return os.OpenRoot(p.dir)
}
func fileList(r *os.Root, dir string) ([]FileInfo, error) {
	name, err := localPath(dir, true)
	if err != nil {
		return nil, err
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	list, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := []FileInfo{}
	for _, d := range list {
		// Links are not shown or followed by the file manager.
		if d.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, e := d.Info()
		if e != nil || !info.IsDir() && !info.Mode().IsRegular() {
			continue
		}
		out = append(out, FileInfo{d.Name(), d.IsDir(), info.Size(), info.ModTime()})
	}
	return out, nil
}
func writeFile(r *os.Root, name string, src io.Reader, limit int64, overwrite bool) error {
	name, err := localPath(name, false)
	if err != nil {
		return err
	}
	if old, e := r.Lstat(name); e == nil {
		if !old.Mode().IsRegular() {
			return errors.New("можно записывать только обычные файлы")
		}
		if !overwrite {
			return errors.New("файл уже существует")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	temp := filepath.Join(filepath.Dir(name), ".upload-"+randomID())
	f, err := r.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer r.Remove(temp)
	n, e := io.Copy(f, io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if n > limit {
		return errors.New("файл превышает лимит размера")
	}
	return r.Rename(temp, name)
}
func archiveImport(p *Project, src io.Reader) error {
	tmp, err := os.CreateTemp(filepath.Dir(p.dir), ".upload-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := io.Copy(tmp, io.LimitReader(src, maxUpload+1))
	if err != nil {
		return err
	}
	if n > maxUpload {
		return errors.New("ZIP превышает 128 МиБ")
	}
	zr, err := zip.NewReader(tmp, n)
	if err != nil {
		return err
	}
	if len(zr.File) > 20000 {
		return errors.New("слишком много файлов в архиве")
	}
	staging, err := os.MkdirTemp(filepath.Dir(p.dir), ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	root, err := os.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer root.Close()
	var total uint64
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		local, err := localPath(name, false)
		if err != nil {
			return fmt.Errorf("ZIP: %w", err)
		}
		if f.FileInfo().IsDir() {
			if err = root.MkdirAll(local, 0700); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return errors.New("ZIP содержит ссылку или специальный файл")
		}
		if f.UncompressedSize64 > maxArchive-total {
			return errors.New("распакованный ZIP превышает 512 МиБ")
		}
		total += f.UncompressedSize64
		if err = root.MkdirAll(filepath.Dir(local), 0700); err != nil {
			return err
		}
		reader, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFile(root, name, reader, int64(f.UncompressedSize64), false)
		reader.Close()
		if err != nil {
			return err
		}
	}
	root.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deleted || p.state != "stopped" && p.state != "failed" {
		return errors.New("остановите приложение перед импортом")
	}
	ls, err := os.ReadDir(p.dir)
	if err != nil {
		return err
	}
	if len(ls) > 0 {
		return errors.New("импорт ZIP разрешён только в пустой проект")
	}
	if err = os.Remove(p.dir); err != nil {
		return err
	}
	if err = os.Rename(staging, p.dir); err != nil {
		_ = os.MkdirAll(p.dir, 0700)
		return err
	}
	p.diskAt = time.Time{}
	return nil
}
func archiveExport(r *os.Root, w io.Writer) error {
	zw := zip.NewWriter(w)
	err := fs.WalkDir(r.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = name
		if d.IsDir() {
			h.Name += "/"
		} else {
			h.Method = zip.Deflate
		}
		entry, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := r.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(entry, f)
		return err
	})
	if err != nil {
		return err
	}
	return zw.Close()
}
func folderPath(parent, name string) string { return path.Join(parent, name) }
