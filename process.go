package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const maxLog = 256 * 1024

type LogBuffer struct {
	mu  sync.Mutex
	buf []byte
	end uint64
}

func (l *LogBuffer) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.end += uint64(len(b))
	if len(b) >= maxLog {
		l.buf = append(l.buf[:0], b[len(b)-maxLog:]...)
	} else {
		drop := len(l.buf) + len(b) - maxLog
		if drop > 0 {
			copy(l.buf, l.buf[drop:])
			l.buf = l.buf[:len(l.buf)-drop]
		}
		l.buf = append(l.buf, b...)
	}
	return len(b), nil
}
func (l *LogBuffer) since(n uint64) (string, uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	start := l.end - uint64(len(l.buf))
	reset := n < start || n > l.end
	if reset {
		n = start
	}
	return strings.ToValidUTF8(string(l.buf[n-start:]), "�"), l.end, reset
}
func (l *LogBuffer) clear() { l.mu.Lock(); l.buf = nil; l.mu.Unlock() }

type Project struct {
	mu         sync.Mutex
	files      sync.RWMutex
	inputMu    sync.Mutex
	cfg        Config
	dir        string
	state      string
	message    string
	proc       *exec.Cmd
	group      *processGroup
	stdin      io.WriteCloser
	done       chan struct{}
	cancel     chan struct{}
	deleted    bool
	wanted     bool
	started    time.Time
	restarts   int
	logs       LogBuffer
	lastCPU    float64
	lastSample time.Time
	cpu        float64
	disk       int64
	diskAt     time.Time
}
type View struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Runtime string  `json:"runtime"`
	State   string  `json:"state"`
	Message string  `json:"message"`
	PID     int     `json:"pid"`
	Uptime  int64   `json:"uptime"`
	CPU     float64 `json:"cpu"`
	RAM     uint64  `json:"ram"`
	Disk    int64   `json:"disk"`
}

func newProject(c Config, dir string) *Project { return &Project{cfg: c, dir: dir, state: "stopped"} }
func (p *Project) note(format string, a ...any) {
	fmt.Fprintf(&p.logs, "\n[GoHost %s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

type step struct {
	exe  string
	args []string
}

func (p *Project) python() string {
	path := filepath.Join(p.dir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		path = filepath.Join(p.dir, ".venv", "Scripts", "python.exe")
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	if runtime.GOOS != "windows" {
		return "python3"
	}
	return "python"
}
func (p *Project) launchStep() step {
	c := p.cfg
	e := c.Entry
	var s step
	switch c.Runtime {
	case "python":
		s = step{p.python(), []string{"-u", e}}
	case "node":
		s = step{"node", []string{e}}
	case "go":
		s = step{"go", []string{"run", e}}
	case "java":
		s = step{"java", []string{e}}
	case "php":
		s = step{"php", []string{e}}
	case "lua":
		s = step{"lua", []string{e}}
	case "bun":
		s = step{"bun", []string{"run", e}}
	case "cpp", "rust":
		s = step{filepath.Join(p.dir, e), nil}
	case "custom":
		s = step{c.Command, nil}
		if strings.ContainsAny(s.exe, "/\\") && !filepath.IsAbs(s.exe) {
			s.exe = filepath.Join(p.dir, s.exe)
		}
	}
	s.args = append(s.args, c.Args...)
	return s
}
func (p *Project) start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deleted {
		return errors.New("проект недоступен")
	}
	if p.state != "stopped" && p.state != "failed" {
		return errors.New("приложение уже запущено")
	}
	p.restarts = 0
	p.wanted = true
	return p.beginLocked([]step{p.launchStep()}, false)
}
func (p *Project) setup(kind, url string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deleted || p.state != "stopped" && p.state != "failed" {
		return errors.New("сначала остановите приложение")
	}
	var steps []step
	switch kind {
	case "packages":
		switch p.cfg.Runtime {
		case "python":
			py := p.python()
			if !filepath.IsAbs(py) {
				steps = append(steps, step{py, []string{"-m", "venv", ".venv"}})
			}
			venv := filepath.Join(p.dir, ".venv", "bin", "python")
			if runtime.GOOS == "windows" {
				venv = filepath.Join(p.dir, ".venv", "Scripts", "python.exe")
			}
			steps = append(steps, step{venv, []string{"-m", "pip", "install", "-r", "requirements.txt"}})
		case "node":
			if runtime.GOOS == "windows" {
				steps = []step{{"cmd.exe", []string{"/d", "/c", "npm", "install"}}}
			} else {
				steps = []step{{"npm", []string{"install"}}}
			}
		case "bun":
			steps = []step{{"bun", []string{"install"}}}
		case "go":
			steps = []step{{"go", []string{"mod", "download"}}}
		default:
			return errors.New("автоустановка пакетов для этой среды не предусмотрена")
		}
	case "git":
		if !strings.HasPrefix(url, "https://github.com/") || strings.ContainsAny(url, "\r\n\t ") {
			return errors.New("укажите HTTPS URL GitHub")
		}
		ls, err := os.ReadDir(p.dir)
		if err != nil {
			return err
		}
		if len(ls) > 0 {
			return errors.New("для клонирования нужна пустая папка проекта")
		}
		steps = []step{{"git", []string{"clone", "--", url, "."}}}
	default:
		return errors.New("неизвестная операция")
	}
	p.wanted = false
	return p.beginLocked(steps, true)
}
func (p *Project) command(s step) *exec.Cmd {
	cmd := exec.Command(s.exe, s.args...)
	cmd.Dir = p.dir
	cmd.Env = os.Environ()
	for k, v := range p.cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdout = &p.logs
	cmd.Stderr = &p.logs
	configureProcess(cmd)
	// The process may spawn descendants that inherit pipes. Do not wait forever on them.
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
func (p *Project) beginLocked(steps []step, setup bool) error {
	p.cancel = make(chan struct{})
	p.done = make(chan struct{})
	p.state = "starting"
	p.message = ""
	p.started = time.Now()
	p.lastSample = time.Time{}
	p.cpu = 0
	if err := p.spawnLocked(steps[0]); err != nil {
		p.state = "failed"
		p.message = err.Error()
		p.note("%s", err)
		p.wanted = false
		close(p.done)
		return err
	}
	if setup {
		p.state = "installing"
	} else {
		p.state = "running"
	}
	go p.wait(steps, setup, p.done, p.cancel)
	return nil
}
func (p *Project) spawnLocked(s step) error {
	cmd := p.command(s)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	group, err := attachProcess(cmd)
	if err != nil {
		stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("process tracking: %w", err)
	}
	p.proc = cmd
	p.stdin = stdin
	p.group = group
	p.note("Запущен %s (PID %d)", filepath.Base(s.exe), cmd.Process.Pid)
	return nil
}
func (p *Project) wait(steps []step, setup bool, done, cancel chan struct{}) {
	defer close(done)
	for i := range steps {
		p.mu.Lock()
		cmd := p.proc
		group := p.group
		p.mu.Unlock()
		err := cmd.Wait()
		p.mu.Lock()
		group.close()
		p.proc = nil
		p.stdin = nil
		p.group = nil
		select {
		case <-cancel:
			p.state = "stopped"
			p.note("Остановлено")
			p.mu.Unlock()
			return
		default:
		}
		if setup && err == nil && i+1 < len(steps) {
			if err = p.spawnLocked(steps[i+1]); err == nil {
				p.mu.Unlock()
				continue
			}
		}
		if err != nil {
			p.state = "failed"
			p.message = err.Error()
			p.note("Ошибка: %s", err)
		} else {
			p.state = "stopped"
			p.note("Процесс завершился")
		}
		if !setup && p.wanted && p.cfg.Restart && !p.deleted {
			if time.Since(p.started) > time.Minute {
				p.restarts = 0
			}
			p.restarts++
			if p.restarts > 8 {
				p.wanted = false
				p.state = "failed"
				p.message = "Превышен лимит автоперезапусков"
				p.note("%s", p.message)
				p.mu.Unlock()
				return
			}
			wait := time.Duration(min(p.restarts*2, 30)) * time.Second
			p.state = "waiting"
			p.note("Автоперезапуск через %s", wait)
			p.mu.Unlock()
			timer := time.NewTimer(wait)
			select {
			case <-cancel:
				timer.Stop()
				p.mu.Lock()
				p.state = "stopped"
				p.mu.Unlock()
				return
			case <-timer.C:
			}
			p.mu.Lock()
			select {
			case <-cancel:
				p.state = "stopped"
				p.mu.Unlock()
				return
			default:
			}
			// Start a new generation only after this one has released its process.
			if e := p.beginLocked([]step{p.launchStep()}, false); e != nil {
				p.note("Автоперезапуск не удался: %s", e)
			}
			p.mu.Unlock()
			return
		}
		p.wanted = false
		p.mu.Unlock()
		return
	}
}
func (p *Project) stop() error {
	p.mu.Lock()
	p.wanted = false
	if p.state == "stopped" || p.state == "failed" {
		p.state = "stopped"
		p.mu.Unlock()
		return nil
	}
	if p.state != "stopping" {
		p.state = "stopping"
		close(p.cancel)
		if p.group != nil {
			p.group.kill()
		}
	}
	done := p.done
	p.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-time.After(8 * time.Second):
		return errors.New("процесс пока не завершился")
	}
}
func (p *Project) input(s string) error {
	if !p.inputMu.TryLock() {
		return errors.New("предыдущая команда ещё выполняется")
	}
	defer p.inputMu.Unlock()
	p.mu.Lock()
	w := p.stdin
	p.mu.Unlock()
	if w == nil {
		return errors.New("приложение не запущено")
	}
	// A blocked stdin must not block other control operations or accumulate writers.
	result := make(chan error, 1)
	go func() { _, e := io.WriteString(w, s+"\n"); result <- e }()
	select {
	case e := <-result:
		return e
	case <-time.After(2 * time.Second):
		_ = w.Close()
		return errors.New("приложение не читает стандартный ввод")
	}
}
func (p *Project) view() View {
	p.mu.Lock()
	v := View{ID: p.cfg.ID, Name: p.cfg.Name, Runtime: p.cfg.Runtime, State: p.state, Message: p.message, Disk: p.disk}
	if p.proc != nil {
		v.PID = p.proc.Process.Pid
		v.Uptime = int64(time.Since(p.started).Seconds())
		ram, cpu := p.group.metrics(v.PID)
		v.RAM = ram
		now := time.Now()
		if !p.lastSample.IsZero() && now.Sub(p.lastSample) >= time.Second {
			p.cpu = max(0, (cpu-p.lastCPU)/now.Sub(p.lastSample).Seconds()*100/float64(runtime.NumCPU()))
			p.lastCPU = cpu
			p.lastSample = now
		} else if p.lastSample.IsZero() {
			p.lastCPU = cpu
			p.lastSample = now
		}
		v.CPU = p.cpu
	}
	stale := time.Since(p.diskAt) > 30*time.Second
	if stale {
		p.diskAt = time.Now()
	}
	p.mu.Unlock()
	if stale {
		go func() {
			var size int64
			_ = filepath.WalkDir(p.dir, func(path string, d os.DirEntry, e error) error {
				if e == nil && !d.IsDir() && d.Type().IsRegular() {
					if info, e := d.Info(); e == nil {
						size += info.Size()
					}
				}
				return nil
			})
			p.mu.Lock()
			p.disk = size
			p.mu.Unlock()
		}()
	}
	return v
}
