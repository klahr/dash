package localrun

import (
	"fmt"
	"maps"
	"math"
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
//
// A process whose parent has exited is still found if that parent's
// process object is: Git for Windows' bash runs a program from a forked
// copy of itself that exits once the program has started, leaving the
// program's parent pid pointing at it, but the bash that forked it holds
// it open (to wait for it), so its own parent can still be read.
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
	running := map[uint32]bool{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs = append(procs, entry{e.ProcessID, e.ParentProcessID})
		running[e.ProcessID] = true
	}
	// Over the snapshot until nothing more joins the tree (a child may be
	// listed before its parent), and only then kill what joined: killing a
	// process may close the last handle on an exited child of it that a
	// process further down still names as its parent.
	var kill []windows.Handle
	defer func() {
		for _, h := range kill {
			terminate(h)
		}
	}()
	for more := true; more; {
		more = false
		dead := map[uint32]bool{} // exited parents that lead nowhere in tree yet
		for _, p := range procs {
			if p.pid == 0 {
				continue
			}
			if _, ok := tree[p.pid]; ok {
				continue
			}
			parentCreated, ok := tree[p.parent]
			var exited map[uint32]int64
			if !ok {
				if running[p.parent] || dead[p.parent] {
					continue
				}
				if exited, parentCreated, ok = exitedAncestors(p.parent, tree, running); !ok {
					dead[p.parent] = true
					continue
				}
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
			maps.Copy(tree, exited)
			tree[p.pid] = created
			kill = append(kill, h)
			more = true
		}
	}
	return len(kill) > 0
}

// exitedAncestorsDepth bounds how many exited processes in a row
// exitedAncestors follows up.
const exitedAncestorsDepth = 8

// exitedAncestors follows parent pids up from pid, a process that isn't
// running, through processes that have exited but whose process objects are
// still open, until one is in tree. It gives those exited processes with
// their creation times, and the creation time of pid, the child's parent. It
// stops at a running process, at one that can't be opened, and at one
// created after its child (a pid since reused).
func exitedAncestors(pid uint32, tree map[uint32]int64, running map[uint32]bool) (map[uint32]int64, int64, bool) {
	exited := map[uint32]int64{}
	var first int64
	child := int64(math.MaxInt64)
	for range exitedAncestorsDepth {
		if pid == 0 || running[pid] {
			return nil, 0, false
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			return nil, 0, false
		}
		created, cerr := creationTime(h)
		var pbi windows.PROCESS_BASIC_INFORMATION
		qerr := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&pbi), uint32(unsafe.Sizeof(pbi)), nil)
		_ = windows.CloseHandle(h)
		if cerr != nil || qerr != nil || created > child {
			return nil, 0, false
		}
		if len(exited) == 0 {
			first = created
		}
		exited[pid] = created
		parent := uint32(pbi.InheritedFromUniqueProcessId)
		if parentCreated, ok := tree[parent]; ok {
			if created < parentCreated {
				return nil, 0, false
			}
			return exited, first, true
		}
		pid, child = parent, created
	}
	return nil, 0, false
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
