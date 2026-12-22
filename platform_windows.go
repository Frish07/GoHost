//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var user32 = syscall.NewLazyDLL("user32.dll")
var shell32 = syscall.NewLazyDLL("shell32.dll")
var psapi = syscall.NewLazyDLL("psapi.dll")

func wide(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func ptr(p *uint16) uintptr { return uintptr(unsafe.Pointer(p)) }
func configureProcess(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

type processGroup struct{ handle uintptr }
type basicLimit struct {
	PerProcessUserTimeLimit, PerJobUserTimeLimit int64
	LimitFlags                                   uint32
	MinimumWorkingSetSize, MaximumWorkingSetSize uintptr
	ActiveProcessLimit                           uint32
	Affinity                                     uintptr
	PriorityClass, SchedulingClass               uint32
}
type ioCounters struct{ ReadOperationCount, WriteOperationCount, OtherOperationCount, ReadTransferCount, WriteTransferCount, OtherTransferCount uint64 }
type extendedLimit struct {
	Basic                                                                        basicLimit
	IO                                                                           ioCounters
	ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed uintptr
}

func attachProcess(c *exec.Cmd) (*processGroup, error) {
	h, _, e := kernel.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return nil, e
	}
	g := &processGroup{h}
	limit := extendedLimit{}
	limit.Basic.LimitFlags = 0x2000 // KILL_ON_JOB_CLOSE
	r, _, e := kernel.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&limit)), unsafe.Sizeof(limit))
	if r == 0 {
		g.close()
		return nil, e
	}
	ph, _, e := kernel.NewProc("OpenProcess").Call(0x0001|0x0100, 0, uintptr(c.Process.Pid))
	if ph == 0 {
		g.close()
		return nil, e
	}
	defer kernel.NewProc("CloseHandle").Call(ph)
	r, _, e = kernel.NewProc("AssignProcessToJobObject").Call(h, ph)
	if r == 0 {
		g.close()
		return nil, e
	}
	return g, nil
}
func (g *processGroup) kill() {
	if g.handle != 0 {
		kernel.NewProc("TerminateJobObject").Call(g.handle, 1)
	}
}
func (g *processGroup) close() {
	if g.handle != 0 {
		kernel.NewProc("CloseHandle").Call(g.handle)
		g.handle = 0
	}
}

type memoryCounters struct {
	Size, PageFaultCount                                                                                             uint32
	PeakWorkingSet, WorkingSet, QuotaPeakPaged, QuotaPaged, QuotaPeakNonPaged, QuotaNonPaged, Pagefile, PeakPagefile uintptr
}
type jobAccounting struct {
	User, Kernel, PeriodUser, PeriodKernel                          int64
	PageFault, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
}

func (g *processGroup) metrics(pid int) (uint64, float64) {
	var accounting jobAccounting
	kernel.NewProc("QueryInformationJobObject").Call(g.handle, 1, uintptr(unsafe.Pointer(&accounting)), unsafe.Sizeof(accounting), 0)
	// Query process IDs in the job (bounded to 512 for light-weight monitoring).
	var ids struct {
		Assigned, Count uint32
		PIDs            [512]uintptr
	}
	r, _, _ := kernel.NewProc("QueryInformationJobObject").Call(g.handle, 3, uintptr(unsafe.Pointer(&ids)), unsafe.Sizeof(ids), 0)
	var ram uint64
	if r != 0 {
		for _, id := range ids.PIDs[:min(int(ids.Count), len(ids.PIDs))] {
			ram += processMemory(id)
		}
	} else {
		ram = processMemory(uintptr(pid))
	}
	return ram, float64(accounting.User+accounting.Kernel) / 1e7
}
func processMemory(pid uintptr) uint64 {
	h, _, _ := kernel.NewProc("OpenProcess").Call(0x0400|0x0010, 0, pid)
	if h == 0 {
		return 0
	}
	defer kernel.NewProc("CloseHandle").Call(h)
	v := memoryCounters{}
	v.Size = uint32(unsafe.Sizeof(v))
	r, _, _ := psapi.NewProc("GetProcessMemoryInfo").Call(h, uintptr(unsafe.Pointer(&v)), uintptr(v.Size))
	if r == 0 {
		return 0
	}
	return uint64(v.WorkingSet)
}
func hostMemory() (uint64, uint64) {
	var st struct {
		Length, Load                                                                         uint32
		Total, Available, PageTotal, PageAvailable, VirtualTotal, VirtualAvailable, Extended uint64
	}
	st.Length = uint32(unsafe.Sizeof(st))
	r, _, _ := kernel.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return 0, 0
	}
	return st.Total - st.Available, st.Total
}
func setAutoRun(on bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	const key = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	var cmd *exec.Cmd
	if on {
		cmd = exec.Command("reg.exe", "add", key, "/v", "GoHost", "/t", "REG_SZ", "/d", `"`+exe+`" --background`, "/f")
	} else {
		query := exec.Command("reg.exe", "query", key, "/v", "GoHost")
		configureProcess(query)
		if query.Run() != nil {
			return nil
		}
		cmd = exec.Command("reg.exe", "delete", key, "/v", "GoHost", "/f")
	}
	configureProcess(cmd)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Windows autostart: %w (%s)", err, b)
	}
	return nil
}
func openPanel(url string) {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		if base == "" {
			continue
		}
		path := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, e := os.Stat(path); e == nil {
			c := exec.Command(path, "--app="+url)
			if c.Start() == nil {
				go c.Wait()
				return
			}
		}
	}
	shell32.NewProc("ShellExecuteW").Call(0, ptr(wide("open")), ptr(wide(url)), 0, 0, 1)
}
func showError(s string) {
	user32.NewProc("MessageBoxW").Call(0, ptr(wide(s)), ptr(wide("GoHost")), 0x10)
}

type point struct{ X, Y int32 }
type message struct {
	HWnd           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Pt             point
	Private        uint32
}
type windowClass struct {
	Style                              uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
}
type notifyIcon struct {
	Size                       uint32
	HWnd                       uintptr
	ID, Flags, CallbackMessage uint32
	Icon                       uintptr
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	Version                    uint32
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	GUID                       [16]byte
	BalloonIcon                uintptr
}

func trayLoop(url string, background bool, done <-chan struct{}, quit func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const callback = 0x8001
	const wmCommand = 0x0111
	const wmDestroy = 2
	const wmClose = 0x10
	const wmEndSession = 0x16
	const openID = 1001
	const exitID = 1002
	var data notifyIcon
	var h uintptr
	inst, _, _ := kernel.NewProc("GetModuleHandleW").Call(0)
	// rsrc assigns ID 1 to the icon group embedded in the Windows executable.
	icon, _, _ := user32.NewProc("LoadIconW").Call(inst, 1)
	if icon == 0 {
		icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512)
	}
	uiLanguage, _, _ := kernel.NewProc("GetUserDefaultUILanguage").Call()
	trayText := func(ru, en string) string {
		if uiLanguage&0x3ff == 0x19 {
			return ru
		}
		return en
	}
	taskbar, _, _ := user32.NewProc("RegisterWindowMessageW").Call(ptr(wide("TaskbarCreated")))
	addIcon := func() bool {
		r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(0, uintptr(unsafe.Pointer(&data)))
		return r != 0
	}
	wndProc := syscall.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
		switch {
		case msg == uint32(taskbar) && taskbar != 0:
			addIcon()
			return 0
		case msg == callback:
			switch lparam {
			case 0x0202, 0x0203:
				go openPanel(url)
			case 0x0205, 0x007b:
				menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
				user32.NewProc("AppendMenuW").Call(menu, 0, openID, ptr(wide(trayText("Открыть GoHost", "Open GoHost"))))
				user32.NewProc("AppendMenuW").Call(menu, 0x800, 0, 0)
				user32.NewProc("AppendMenuW").Call(menu, 0, exitID, ptr(wide(trayText("Выйти из GoHost", "Quit GoHost"))))
				var pt point
				user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
				user32.NewProc("SetForegroundWindow").Call(hwnd)
				selection, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100|0x2, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
				user32.NewProc("DestroyMenu").Call(menu)
				user32.NewProc("PostMessageW").Call(hwnd, 0, 0, 0)
				if selection == openID {
					go openPanel(url)
				}
				if selection == exitID {
					r, _, _ := user32.NewProc("MessageBoxW").Call(hwnd, ptr(wide(trayText("Остановить все приложения и выйти из GoHost?", "Stop all applications and quit GoHost?"))), ptr(wide("GoHost")), 0x24)
					if r == 6 {
						go quit()
					}
				}
			}
			return 0
		case msg == wmClose:
			user32.NewProc("DestroyWindow").Call(hwnd)
			return 0
		case msg == wmDestroy:
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		case msg == wmEndSession:
			if wparam != 0 {
				quit()
			}
			return 0
		case msg == wmCommand:
			return 0
		}
		r, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), wparam, lparam)
		return r
	})
	name := wide("GoHostTray")
	wc := windowClass{WndProc: wndProc, Instance: inst, Icon: icon, ClassName: name}
	r, _, e := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&wc)))
	if r == 0 {
		return e
	}
	h, _, e = user32.NewProc("CreateWindowExW").Call(0, ptr(name), ptr(wide("GoHost")), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if h == 0 {
		return e
	}
	data.Size = uint32(unsafe.Sizeof(data))
	data.HWnd = h
	data.ID = 1
	data.Flags = 1 | 2 | 4
	data.CallbackMessage = callback
	data.Icon = icon
	tip, _ := syscall.UTF16FromString(trayText("GoHost — локальный хостинг", "GoHost — local hosting"))
	copy(data.Tip[:], tip)
	if !addIcon() {
		user32.NewProc("DestroyWindow").Call(h)
		return fmt.Errorf("cannot create tray icon")
	}
	defer shell32.NewProc("Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&data)))
	go func() { <-done; user32.NewProc("PostMessageW").Call(h, wmClose, 0, 0) }()
	if !background {
		go openPanel(url)
	}
	var msg message
	for {
		r, _, e := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) == -1 {
			return e
		}
		if r == 0 {
			break
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
	return nil
}
