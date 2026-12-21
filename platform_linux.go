//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

type processGroup struct{ pid int }

func configureProcess(c *exec.Cmd)                     { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func attachProcess(c *exec.Cmd) (*processGroup, error) { return &processGroup{c.Process.Pid}, nil }
func (g *processGroup) kill()                          { _ = syscall.Kill(-g.pid, syscall.SIGKILL) }
func (g *processGroup) close()                         { g.kill() }
func (g *processGroup) metrics(pid int) (uint64, float64) {
	// Linux /proc uses USER_HZ=100 ticks/sec on supported architectures.
	var ram uint64
	var cpu float64
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		id, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", id))
		if err != nil {
			continue
		}
		stat := string(b)
		i := strings.LastIndex(stat, ")")
		if i < 0 {
			continue
		}
		f := strings.Fields(stat[i+1:])
		if len(f) < 22 {
			continue
		}
		pg, _ := strconv.Atoi(f[2])
		if pg != g.pid {
			continue
		}
		ut, _ := strconv.ParseFloat(f[11], 64)
		st, _ := strconv.ParseFloat(f[12], 64)
		cpu += (ut + st) / 100
		pages, _ := strconv.ParseUint(f[21], 10, 64)
		ram += pages * uint64(os.Getpagesize())
	}
	return ram, cpu
}
func hostMemory() (uint64, uint64) {
	b, _ := os.ReadFile("/proc/meminfo")
	var total, avail uint64
	for _, s := range strings.Split(string(b), "\n") {
		f := strings.Fields(s)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(f[1], 10, 64)
		if f[0] == "MemTotal:" {
			total = n * 1024
		}
		if f[0] == "MemAvailable:" {
			avail = n * 1024
		}
	}
	if avail > total {
		return 0, total
	}
	return total - avail, total
}
func setAutoRun(on bool) error {
	if on {
		return errors.New("автозапуск доступен только на Windows")
	}
	return nil
}
func openPanel(url string) {
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		c := exec.Command("xdg-open", url)
		if c.Start() == nil {
			go c.Wait()
		}
	}
}
func showError(s string) { fmt.Fprintln(os.Stderr, s) }
func trayLoop(url string, background bool, done <-chan struct{}, quit func()) error {
	fmt.Println("GoHost:", url)
	if !background {
		openPanel(url)
	}
	<-done
	return nil
}
