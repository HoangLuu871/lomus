package agents

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processes lists what runs on this computer. Command lines and start times
// are only known for the user's own programs, which is all that sessions hold.
func processes() (map[int]*proc, map[int][]int) {
	procs, children := map[int]*proc{}, map[int][]int{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return procs, children
	}
	defer windows.CloseHandle(snap)
	started := map[int]int64{}
	e := windows.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		p := &proc{pid: int(e.ProcessID), ppid: int(e.ParentProcessID)}
		args := []string{windows.UTF16ToString(e.ExeFile[:])}
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID); err == nil {
			var born, x, y, z windows.Filetime
			if windows.GetProcessTimes(h, &born, &x, &y, &z) == nil {
				started[p.pid] = born.Nanoseconds()
			}
			if runners[strings.TrimSuffix(strings.ToLower(args[0]), ".exe")] { // the script tells what it is
				if more, err := windows.DecomposeCommandLine(commandLine(h)); err == nil && len(more) > 1 {
					args = append(args, more[1:]...)
				}
			}
			windows.CloseHandle(h)
		}
		p.kind = windowsKind(args)
		procs[p.pid] = p
	}
	for pid, p := range procs {
		// Windows reuses ids, so a "parent" may be a stranger that came later.
		if started[p.ppid] <= started[pid] {
			children[p.ppid] = append(children[p.ppid], pid)
		}
	}
	return procs, children
}

func commandLine(h windows.Handle) string {
	buf := make([]byte, 64<<10+int(unsafe.Sizeof(windows.NTUnicodeString{})))
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n) != nil {
		return ""
	}
	return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
}
