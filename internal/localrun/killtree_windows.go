package localrun

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// killTreeRounds bounds how many times KillTree looks again for processes
// the tree started while it was being killed.
const killTreeRounds = 50

// KillTree forcibly ends the process pid and every process it started.
//
// It kills pid first, so it starts nothing more, then finds the processes
// whose parent is one it killed, kills those, and looks again, until a look
// finds none. A process keeps its parent's pid after the parent dies, so the
// grandchildren of a killed child are still found. (taskkill /T walks the
// tree once: a child started while it walks, or one orphaned by it, is left
// running, holding the command's output pipes and working directory.)
//
// A process only counts as a child if it was created after its parent, so
// a pid Windows has since reused for something else is left alone.
func KillTree(pid int) error {
	root, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	created, err := creationTime(root)
	if err != nil {
		_ = windows.CloseHandle(root)
		return fmt.Errorf("process %d: %w", pid, err)
	}
	terminate(root) // fails only if it has exited already
	tree := map[uint32]int64{uint32(pid): created}
	for range killTreeRounds {
		if !killChildren(tree) {
			break
		}
	}
	return nil
}

// killChildren kills the running processes whose parent is in tree, adding
// them to it, and reports whether it found any.
func killChildren(tree map[uint32]int64) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	type entry struct{ pid, parent uint32 }
	var procs []entry
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs = append(procs, entry{e.ProcessID, e.ParentProcessID})
	}
	found := false
	// Over the snapshot until nothing more joins the tree: a child may be
	// listed before its parent.
	for more := true; more; {
		more = false
		for _, p := range procs {
			parentCreated, ok := tree[p.parent]
			if !ok || p.pid == 0 {
				continue
			}
			if _, ok := tree[p.pid]; ok {
				continue
			}
			h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, p.pid)
			if err != nil {
				continue // gone already, or not ours to kill
			}
			created, err := creationTime(h)
			if err != nil || created < parentCreated {
				_ = windows.CloseHandle(h) // its parent pid is a reused one
				continue
			}
			tree[p.pid] = created
			terminate(h)
			found, more = true, true
		}
	}
	return found
}

// terminate kills the process h, waits briefly for it to be gone (so it
// starts nothing more), and closes h.
func terminate(h windows.Handle) {
	_ = windows.TerminateProcess(h, 1)
	_, _ = windows.WaitForSingleObject(h, 1000)
	_ = windows.CloseHandle(h)
}

func creationTime(h windows.Handle) (int64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return created.Nanoseconds(), nil
}
