package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type API struct {
	m           *Manager
	token, host string
	web         http.Handler
}

func newAPI(m *Manager, token, host string, web fs.FS) *API {
	return &API{m, token, host, http.FileServer(http.FS(web))}
}
func reply(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(data)
}
func failure(w http.ResponseWriter, status int, e error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": e.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return errors.New("некорректный JSON")
	}
	return nil
}
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if r.Host != a.host {
		failure(w, 403, errors.New("invalid host"))
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		a.web.ServeHTTP(w, r)
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && origin != "http://"+a.host {
		failure(w, 403, errors.New("invalid origin"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-GoHost-Token")), []byte(a.token)) != 1 {
		failure(w, 401, errors.New("Откройте панель через GoHost в трее"))
		return
	}
	if r.URL.Path == "/api/health" {
		reply(w, map[string]bool{"ok": true})
		return
	}
	if r.URL.Path == "/api/settings" {
		if r.Method == "GET" {
			a.m.mu.RLock()
			s := a.m.settings
			a.m.mu.RUnlock()
			reply(w, map[string]any{"autoRun": s.AutoRun, "windows": isWindows(), "dataDir": a.m.root})
			return
		}
		if r.Method == "PUT" {
			var s Settings
			if e := decode(w, r, &s); e != nil {
				failure(w, 400, e)
				return
			}
			a.result(w, a.m.changeSettings(s))
			return
		}
	}
	if r.URL.Path == "/api/projects" {
		switch r.Method {
		case "GET":
			vs := []View{}
			for _, p := range a.m.all() {
				vs = append(vs, p.view())
			}
			sort.Slice(vs, func(i, j int) bool { return vs[i].Name < vs[j].Name })
			used, total := hostMemory()
			reply(w, map[string]any{"projects": vs, "hostRam": used, "hostTotal": total, "cores": runtime.NumCPU()})
			return
		case "POST":
			var c Config
			if e := decode(w, r, &c); e != nil {
				failure(w, 400, e)
				return
			}
			p, e := a.m.create(c)
			if e != nil {
				failure(w, 400, e)
				return
			}
			reply(w, p.view())
			return
		}
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/projects/") || len(parts) > 2 {
		failure(w, 404, errors.New("not found"))
		return
	}
	p := a.m.get(parts[0])
	if p == nil {
		failure(w, 404, errors.New("проект не найден"))
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	if action == "" {
		switch r.Method {
		case "GET":
			p.mu.Lock()
			c := p.cfg
			p.mu.Unlock()
			reply(w, map[string]any{"config": c, "status": p.view()})
			return
		case "PUT":
			var c Config
			if e := decode(w, r, &c); e != nil {
				failure(w, 400, e)
				return
			}
			a.result(w, a.m.update(p, c))
			return
		case "DELETE":
			a.result(w, a.m.remove(p))
			return
		}
	}
	if r.Method == "POST" {
		switch action {
		case "start":
			a.result(w, p.start())
			return
		case "stop":
			a.result(w, p.stop())
			return
		case "restart":
			if e := p.stop(); e != nil {
				failure(w, 400, e)
				return
			}
			a.result(w, p.start())
			return
		case "packages":
			a.result(w, p.setup("packages", ""))
			return
		case "git":
			var v struct {
				URL string `json:"url"`
			}
			if e := decode(w, r, &v); e != nil {
				failure(w, 400, e)
				return
			}
			a.result(w, p.setup("git", v.URL))
			return
		case "input":
			var v struct {
				Text string `json:"text"`
			}
			if e := decode(w, r, &v); e != nil {
				failure(w, 400, e)
				return
			}
			if len(v.Text) > 8192 {
				failure(w, 400, errors.New("слишком длинная строка"))
				return
			}
			a.result(w, p.input(v.Text))
			return
		}
	}
	switch action {
	case "logs":
		if r.Method == "GET" {
			n, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
			content, end, reset := p.logs.since(n)
			reply(w, map[string]any{"text": content, "next": end, "reset": reset})
			return
		}
		if r.Method == "DELETE" {
			p.logs.clear()
			reply(w, map[string]bool{"ok": true})
			return
		}
	case "files", "file", "mkdir", "import", "backup":
		a.fileAPI(w, r, p, action)
		return
	}
	failure(w, 405, errors.New("операция не поддерживается"))
}
func (a *API) result(w http.ResponseWriter, e error) {
	if e != nil {
		failure(w, 400, e)
	} else {
		reply(w, map[string]bool{"ok": true})
	}
}
func (a *API) fileAPI(w http.ResponseWriter, r *http.Request, p *Project, action string) {
	write := r.Method != "GET"
	if write {
		p.files.Lock()
		defer p.files.Unlock()
	} else {
		p.files.RLock()
		defer p.files.RUnlock()
	}
	if action == "import" && r.Method == "POST" {
		a.result(w, archiveImport(p, r.Body))
		return
	}
	root, e := p.root()
	if e != nil {
		failure(w, 400, e)
		return
	}
	defer root.Close()
	name := r.URL.Query().Get("path")
	if action == "files" && r.Method == "GET" {
		v, e := fileList(root, name)
		if e != nil {
			failure(w, 400, e)
			return
		}
		sort.Slice(v, func(i, j int) bool {
			if v[i].Directory != v[j].Directory {
				return v[i].Directory
			}
			return strings.ToLower(v[i].Name) < strings.ToLower(v[j].Name)
		})
		reply(w, v)
		return
	}
	if action == "backup" && r.Method == "GET" {
		p.mu.Lock()
		id := p.cfg.ID
		p.mu.Unlock()
		// Build first, so an archive failure does not yield a silently truncated download.
		f, e := os.CreateTemp("", "gohost-backup-*.zip")
		if e != nil {
			failure(w, 400, e)
			return
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if e = archiveExport(root, f); e != nil {
			failure(w, 400, e)
			return
		}
		if _, e = f.Seek(0, 0); e != nil {
			failure(w, 400, e)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "GoHost-" + id[:8] + ".zip"}))
		http.ServeContent(w, r, "backup.zip", time.Time{}, f)
		return
	}
	local, e := localPath(name, false)
	if e != nil {
		failure(w, 400, e)
		return
	}
	if action == "mkdir" && r.Method == "POST" {
		a.result(w, root.Mkdir(local, 0700))
		return
	}
	if action == "file" {
		switch r.Method {
		case "GET":
			info, e := root.Lstat(local)
			if e != nil || !info.Mode().IsRegular() {
				failure(w, 400, errors.New("файл недоступен"))
				return
			}
			f, e := root.Open(local)
			if e != nil {
				failure(w, 400, e)
				return
			}
			defer f.Close()
			if r.URL.Query().Get("download") == "1" {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
				http.ServeContent(w, r, path.Base(name), info.ModTime(), f)
				return
			}
			if info.Size() > maxText {
				failure(w, 400, errors.New("для редактирования доступны файлы до 2 МиБ"))
				return
			}
			b, e := io.ReadAll(io.LimitReader(f, maxText+1))
			if e != nil {
				failure(w, 400, e)
				return
			}
			if len(b) > maxText || strings.ContainsRune(string(b), 0) || strings.ToValidUTF8(string(b), "") != string(b) {
				failure(w, 400, errors.New("не текстовый файл UTF-8"))
				return
			}
			reply(w, map[string]string{"text": string(b)})
			return
		case "PUT":
			a.result(w, writeFile(root, name, r.Body, maxUpload, r.URL.Query().Get("overwrite") == "1"))
			return
		case "DELETE":
			a.result(w, root.RemoveAll(local))
			return
		}
	}
	failure(w, 405, fmt.Errorf("операция не поддерживается"))
}
