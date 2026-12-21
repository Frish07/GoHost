package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Config struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Runtime   string            `json:"runtime"`
	Entry     string            `json:"entry"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	AutoStart bool              `json:"autoStart"`
	Restart   bool              `json:"restart"`
}

type Settings struct {
	AutoRun bool `json:"autoRun"`
}
type stored struct {
	Settings Settings `json:"settings"`
	Projects []Config `json:"projects"`
}

type Manager struct {
	mu       sync.RWMutex
	root     string
	settings Settings
	projects map[string]*Project
	closing  bool
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func newManager(root string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Join(root, "projects"), 0700); err != nil {
		return nil, err
	}
	m := &Manager{root: root, projects: make(map[string]*Project)}
	raw, err := os.ReadFile(filepath.Join(root, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var st stored
	if err = json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	m.settings = st.Settings
	for _, c := range st.Projects {
		if len(c.ID) != 32 {
			return nil, errors.New("invalid project ID")
		}
		if _, err := hex.DecodeString(c.ID); err != nil {
			return nil, err
		}
		if err := validateConfig(c); err != nil {
			return nil, err
		}
		p := newProject(c, filepath.Join(root, "projects", c.ID))
		if err := os.MkdirAll(p.dir, 0700); err != nil {
			return nil, err
		}
		m.projects[c.ID] = p
	}
	return m, nil
}
func (m *Manager) saveLocked() error {
	st := stored{Settings: m.settings, Projects: []Config{}}
	for _, p := range m.projects {
		p.mu.Lock()
		st.Projects = append(st.Projects, p.cfg)
		p.mu.Unlock()
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(m.root, ".config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(m.root, "config.json"))
}
func validateConfig(c Config) error {
	if strings.TrimSpace(c.Name) == "" || len(c.Name) > 100 {
		return errors.New("название должно содержать 1–100 символов")
	}
	switch c.Runtime {
	case "python", "node", "go", "java", "php", "rust", "cpp", "lua", "bun", "custom":
	default:
		return errors.New("неизвестная среда выполнения")
	}
	if c.Runtime == "custom" {
		if strings.TrimSpace(c.Command) == "" {
			return errors.New("укажите исполняемый файл")
		}
	} else if c.Entry == "" || !filepath.IsLocal(c.Entry) || c.Entry == "." && c.Runtime != "go" {
		return errors.New("укажите относительный путь к файлу запуска")
	}
	for k, v := range c.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return errors.New("некорректная переменная окружения")
		}
	}
	for _, a := range append(append([]string{}, c.Args...), c.Command, c.Entry) {
		if strings.ContainsRune(a, 0) {
			return errors.New("некорректный аргумент")
		}
	}
	return nil
}
func (m *Manager) create(c Config) (*Project, error) {
	c.ID = randomID()
	if err := validateConfig(c); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, errors.New("менеджер завершает работу")
	}
	p := newProject(c, filepath.Join(m.root, "projects", c.ID))
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return nil, err
	}
	m.projects[c.ID] = p
	if err := m.saveLocked(); err != nil {
		delete(m.projects, c.ID)
		os.RemoveAll(p.dir)
		return nil, err
	}
	return p, nil
}
func (m *Manager) get(id string) *Project { m.mu.RLock(); defer m.mu.RUnlock(); return m.projects[id] }
func (m *Manager) all() []*Project {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ps := make([]*Project, 0, len(m.projects))
	for _, p := range m.projects {
		ps = append(ps, p)
	}
	return ps
}
func (m *Manager) update(p *Project, c Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.mu.Lock()
	if p.deleted || p.state != "stopped" && p.state != "failed" {
		p.mu.Unlock()
		return errors.New("сначала остановите приложение")
	}
	c.ID = p.cfg.ID
	if err := validateConfig(c); err != nil {
		p.mu.Unlock()
		return err
	}
	old := p.cfg
	p.cfg = c
	p.mu.Unlock()
	if err := m.saveLocked(); err != nil {
		p.mu.Lock()
		p.cfg = old
		p.mu.Unlock()
		return err
	}
	return nil
}
func (m *Manager) remove(p *Project) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.mu.Lock()
	if p.deleted || p.state != "stopped" && p.state != "failed" {
		p.mu.Unlock()
		return errors.New("сначала остановите приложение")
	}
	p.deleted = true
	id := p.cfg.ID
	p.mu.Unlock()
	delete(m.projects, id)
	if err := m.saveLocked(); err != nil {
		m.projects[id] = p
		p.mu.Lock()
		p.deleted = false
		p.mu.Unlock()
		return err
	}
	p.files.Lock()
	defer p.files.Unlock()
	return os.RemoveAll(p.dir)
}
func (m *Manager) changeSettings(s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := setAutoRun(s.AutoRun); err != nil {
		return err
	}
	old := m.settings
	m.settings = s
	if err := m.saveLocked(); err != nil {
		m.settings = old
		_ = setAutoRun(old.AutoRun)
		return err
	}
	return nil
}
func (m *Manager) shutdown() {
	m.mu.Lock()
	m.closing = true
	ps := make([]*Project, 0, len(m.projects))
	for _, p := range m.projects {
		ps = append(ps, p)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range ps {
		wg.Add(1)
		go func() { defer wg.Done(); p.mu.Lock(); p.deleted = true; p.mu.Unlock(); _ = p.stop() }()
	}
	wg.Wait()
}
