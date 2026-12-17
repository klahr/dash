package runnerctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/klahr/dash/internal/doctor"
	"github.com/klahr/dash/internal/tunnel"
)

// doctor runs `dash runner doctor`: the runner's checks (Doctor) from the
// command line, with their fixes; --fix offers to run each.
func (c *CLI) doctor(ctx context.Context, args []string) error {
	fs, data := c.flags("doctor", "Checks this computer as the runner sees it: what it needs, and the features it\nwould lose without a tool. Each problem comes with a command that fixes it;\n--fix asks, one by one, whether to run them.")
	fix := fs.Bool("fix", false, "ask whether to run each fix")
	claudeBin := fs.String("claude", "claude", "Claude Code binary the runner uses")
	if err := c.parse(fs, args, data); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	creds, err := tunnel.LoadCredentials(c.credsPath(*data))
	if err != nil {
		return errors.New("not registered yet: run dash runner setup --server <hub URL> --code <code> first")
	}
	svc, err := c.newService(*data)
	if err != nil {
		return err
	}
	st := svc.State()
	service := st != "not installed" && !strings.HasPrefix(st, "unsupported")
	rep := c.newDoctor(creds.Server, *claudeBin, svc.Bin, *data, service).Run(ctx)
	fmt.Fprintf(c.Out, "Checking this computer (%s):\n", rep.System)
	fmt.Fprint(c.Out, FormatReport(rep.Checks))
	fmt.Fprintln(c.Out, "The tools of the hub's projects are checked by the running runner: see the hub's Runners page.")
	if *fix {
		c.offerFixes(ctx, rep.Checks, svc.Bin)
	} else if hasFix(rep.Checks) {
		fmt.Fprintln(c.Out, "To be asked whether to run each fix: dash runner doctor --fix")
	}
	return nil
}

// newDoctor is the Doctor for this computer as a runner of server, with
// data as its data directory, started by the service or not.
func (c *CLI) newDoctor(server, claudeBin, bin, data string, service bool) *Doctor {
	abs, err := filepath.Abs(data)
	if err != nil {
		abs = data
	}
	return &Doctor{Preflight: c.Preflight, Server: server, ClaudeBin: claudeBin,
		Sandbox: SandboxOf(os.Getenv, abs), Bin: bin, Data: abs, Service: service, Processes: c.Processes}
}

// setupDoctor ends `dash runner setup`: the optional checks that failed,
// each with its fix, which fix offers to run. (Setup checked the required
// ones before registering.)
func (c *CLI) setupDoctor(ctx context.Context, d *Doctor, fix bool) {
	var todo []doctor.Check
	for _, ch := range d.Run(ctx).Checks {
		if ch.Group == doctor.GroupFeatures && ch.Status != doctor.OK {
			todo = append(todo, ch)
		}
	}
	if len(todo) == 0 {
		return
	}
	fmt.Fprintln(c.Out, "\nOptional, for every feature of the runner:")
	fmt.Fprint(c.Out, FormatReport(todo))
	if fix {
		c.offerFixes(ctx, todo, d.Bin)
		return
	}
	if hasFix(todo) {
		fmt.Fprintln(c.Out, "To be asked whether to run each fix: dash runner doctor --fix")
	}
}

// FormatReport renders the doctor's checks for the terminal, as
// FormatChecks does the preflight's.
func FormatReport(cs []doctor.Check) string {
	var b strings.Builder
	for _, c := range cs {
		mark := map[doctor.Status]string{doctor.OK: "ok  ", doctor.Warning: "warn", doctor.Error: "FAIL"}[c.Status]
		fmt.Fprintf(&b, "  [%s] %-7s %s\n", mark, c.Name, c.Message)
		if c.Status != doctor.OK && c.Fix != "" {
			fmt.Fprintf(&b, "         %7s → %s\n", "", c.Fix)
		}
	}
	return b.String()
}

func hasFix(cs []doctor.Check) bool {
	for _, c := range cs {
		if c.Status != doctor.OK && c.Fix != "" {
			return true
		}
	}
	return false
}

// offerFixes asks on the terminal, check by check, whether to run its fix,
// and runs those the user says yes to. Without a terminal (the install
// script piped into sh by a program, say) it only says how to ask later.
func (c *CLI) offerFixes(ctx context.Context, cs []doctor.Check, bin string) {
	if !hasFix(cs) {
		return
	}
	open := c.Terminal
	if open == nil {
		open = openTerminal
	}
	in, out, closeTerm, err := open()
	if err != nil {
		fmt.Fprintln(c.Out, "No terminal to ask on; to be asked later: dash runner doctor --fix")
		return
	}
	defer closeTerm()
	r := bufio.NewReader(in)
	ran := false
	for _, ch := range cs {
		if ch.Status == doctor.OK || ch.Fix == "" {
			continue
		}
		fmt.Fprintf(out, "\nFix %s? It runs:\n    %s\nRun it now? [y/N] ", ch.Name, ch.Fix)
		line, err := r.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(out)
			return
		}
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			continue
		}
		ran = true
		run := c.RunFix
		if run == nil {
			run = runFix
		}
		if err := run(ctx, ch.Fix, bin, in, c.Out, c.Err); err != nil {
			fmt.Fprintf(c.Out, "The fix for %s failed (%v); run it yourself, or skip it.\n", ch.Name, err)
		}
	}
	if ran {
		fmt.Fprintln(c.Out, "\nCheck again with: dash runner doctor")
	}
}

// runFix runs a doctor's fix command in the system's shell (sh, or
// PowerShell on Windows, as the fixes are written for), with the terminal
// as its input (installers and logins ask questions) and the dash binary's
// folder on its PATH (fixes run `dash runner install`).
func runFix(ctx context.Context, fix, bin string, in io.Reader, stdout, stderr io.Writer) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", fix)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", fix)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, stdout, stderr
	if bin != "" {
		cmd.Env = append(os.Environ(), "PATH="+ServicePath(os.Getenv("PATH"), filepath.Dir(bin)))
	}
	return cmd.Run()
}

// openTerminal opens the controlling terminal, never stdin: the install
// script's stdin is the script itself.
func openTerminal() (io.Reader, io.Writer, func(), error) {
	if runtime.GOOS == "windows" {
		in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
		if err != nil {
			return nil, nil, nil, err
		}
		out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
		if err != nil {
			in.Close()
			return nil, nil, nil, err
		}
		return in, out, func() { in.Close(); out.Close() }, nil
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	return tty, tty, func() { tty.Close() }, nil
}
