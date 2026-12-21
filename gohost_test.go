package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out:", what)
}
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("GOHOST_TEST_HELPER") {
	case "echo":
		fmt.Println("ready")
		b := make([]byte, 128)
		n, _ := os.Stdin.Read(b)
		fmt.Printf("received:%s", b[:n])
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "fail":
		time.Sleep(250 * time.Millisecond)
		fmt.Println("failed intentionally")
		os.Exit(7)
	}
}
func makeManager(t *testing.T) *Manager {
	t.Helper()
	m, e := newManager(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(m.shutdown)
	return m
}
func helperConfig(t *testing.T, mode string) Config {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return Config{Name: "Example", Runtime: "custom", Command: exe, Args: []string{"-test.run=^TestHelperProcess$"}, Env: map[string]string{"GOHOST_TEST_HELPER": mode}}
}
func TestLifecycle(t *testing.T) {
	m := makeManager(t)
	p, e := m.create(helperConfig(t, "echo"))
	if e != nil {
		t.Fatal(e)
	}
	if e = p.start(); e != nil {
		t.Fatal(e)
	}
	eventually(t, "process output", func() bool { s, _, _ := p.logs.since(0); return strings.Contains(s, "ready") })
	if v := p.view(); v.State != "running" || v.PID == 0 {
		t.Fatalf("bad status: %+v", v)
	}
	if e = p.input("hello"); e != nil {
		t.Fatal(e)
	}
	eventually(t, "stdin echo", func() bool { s, _, _ := p.logs.since(0); return strings.Contains(s, "received:hello") })
	if e = p.start(); e == nil {
		t.Fatal("duplicate start accepted")
	}
	if e = p.stop(); e != nil {
		t.Fatal(e)
	}
	if v := p.view(); v.State != "stopped" || v.PID != 0 {
		t.Fatalf("bad stop: %+v", v)
	}
	if e = p.start(); e != nil {
		t.Fatal(e)
	}
	if e = p.stop(); e != nil {
		t.Fatal(e)
	}
}
func TestAutoRestartCancellation(t *testing.T) {
	m := makeManager(t)
	c := helperConfig(t, "fail")
	c.Restart = true
	p, e := m.create(c)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.start(); e != nil {
		t.Fatal(e)
	}
	eventually(t, "restart delay", func() bool { return p.view().State == "waiting" })
	eventually(t, "second attempt", func() bool { s, _, _ := p.logs.since(0); return strings.Count(s, "failed intentionally") >= 2 })
	if e = p.stop(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(100 * time.Millisecond)
	if p.view().State != "stopped" {
		t.Fatal("restart wasn't cancelled")
	}
}
func TestPersistence(t *testing.T) {
	m := makeManager(t)
	c := Config{Name: "Telegram", Runtime: "python", Entry: "bot.py", Env: map[string]string{"BOT_TOKEN": "example"}, Restart: true}
	p, e := m.create(c)
	if e != nil {
		t.Fatal(e)
	}
	p.cfg.Name = "Telegram updated"
	if e = m.update(p, p.cfg); e != nil {
		t.Fatal(e)
	}
	again, e := newManager(m.root)
	if e != nil {
		t.Fatal(e)
	}
	q := again.get(p.cfg.ID)
	if q == nil || q.cfg.Name != "Telegram updated" || q.cfg.Env["BOT_TOKEN"] != "example" || !q.cfg.Restart {
		t.Fatal("lost config")
	}
	if e = m.remove(p); e != nil {
		t.Fatal(e)
	}
	again, e = newManager(m.root)
	if e != nil {
		t.Fatal(e)
	}
	if again.get(p.cfg.ID) != nil {
		t.Fatal("deleted project still present")
	}
}
func TestLogBound(t *testing.T) {
	var l LogBuffer
	b := bytes.Repeat([]byte("a"), maxLog+128)
	l.Write(b)
	s, next, reset := l.since(0)
	if len(s) != maxLog || next != uint64(len(b)) || !reset {
		t.Fatalf("bad ring: %d %d %v", len(s), next, reset)
	}
	l.Write([]byte("end"))
	s, _, reset = l.since(next)
	if s != "end" || reset {
		t.Fatal("incremental log failed")
	}
	l.clear()
	s, _, _ = l.since(0)
	if s != "" {
		t.Fatal("clear failed")
	}
}
func makeZip(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, e := z.Create(name)
	if e != nil {
		t.Fatal(e)
	}
	io.WriteString(f, content)
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestFilesAndArchives(t *testing.T) {
	m := makeManager(t)
	p, e := m.create(Config{Name: "Files", Runtime: "python", Entry: "bot.py"})
	if e != nil {
		t.Fatal(e)
	}
	if e = archiveImport(p, bytes.NewReader(makeZip(t, "../escape.txt", "bad"))); e == nil {
		t.Fatal("zip slip accepted")
	}
	if e = archiveImport(p, bytes.NewReader(makeZip(t, "folder/bot.py", "print('ok')"))); e != nil {
		t.Fatal(e)
	}
	r, e := p.root()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if e = writeFile(r, "../escape.txt", strings.NewReader("bad"), 100, false); e == nil {
		t.Fatal("traversal accepted")
	}
	if e = writeFile(r, "folder/bot.py", strings.NewReader("bad"), 100, false); e == nil {
		t.Fatal("overwrite accepted")
	}
	if e = writeFile(r, "folder/bot.py", strings.NewReader("updated"), 100, true); e != nil {
		t.Fatal(e)
	}
	if e = writeFile(r, "too-big", strings.NewReader("abc"), 2, false); e == nil {
		t.Fatal("size cap bypassed")
	}
	if _, e = r.Stat("too-big"); !os.IsNotExist(e) {
		t.Fatal("partial file saved")
	}
	// Links escaping the project cannot be used even if a trusted program created one.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	os.WriteFile(outside, []byte("secret"), 0600)
	if e = os.Symlink(outside, filepath.Join(p.dir, "link")); e == nil {
		if f, e := r.Open("link"); e == nil {
			f.Close()
			t.Fatal("root escaped")
		}
	}
	list, e := fileList(r, "folder")
	if e != nil || len(list) != 1 || list[0].Name != "bot.py" {
		t.Fatalf("bad listing: %+v %v", list, e)
	}
	var b bytes.Buffer
	if e = archiveExport(r, &b); e != nil {
		t.Fatal(e)
	}
	zr, e := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if e != nil {
		t.Fatal(e)
	}
	f, e := fs.ReadFile(zr, "folder/bot.py")
	if e != nil || string(f) != "updated" {
		t.Fatalf("bad export: %s %v", f, e)
	}
	if _, e = fs.Stat(zr, "link"); e == nil {
		t.Fatal("export included a link")
	}
}
func TestAPI(t *testing.T) {
	m := makeManager(t)
	web, _ := fs.Sub(assets, "web")
	a := newAPI(m, "token", "127.0.0.1:47781", web)
	req := func(method, path, host, token, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:47781"+path, strings.NewReader(body))
		r.Host = host
		r.Header.Set("X-GoHost-Token", token)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	host := "127.0.0.1:47781"
	if w := req("GET", "/api/projects", host, "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := req("GET", "/api/projects", "evil.test", "token", "", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := req("GET", "/api/projects", host, "token", "http://evil.test", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := req("POST", "/api/projects", host, "token", "", `{"name":"Bot","runtime":"python","entry":"bot.py","env":{"SECRET":"test"}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v View
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	base := "/api/projects/" + v.ID
	w = req(http.MethodPut, base+"/file?path=bot.py", host, "token", "", "print(42)")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req("GET", base+"/file?path=bot.py", host, "token", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "print(42)") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req("DELETE", base+"/file?path=../config.json", host, "token", "", "")
	if w.Code == 200 {
		t.Fatal("traversal")
	}
	w = req("DELETE", base, host, "token", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
