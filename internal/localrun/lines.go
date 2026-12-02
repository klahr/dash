package localrun

import (
	"bufio"
	"bytes"
	"io"
)

// PumpLines calls fn with each line read from r, without its line ending,
// until r ends. A line longer than max bytes is skipped, not passed on, and
// reading goes on after it: r is always read to the end, so the process
// writing it never blocks on a full pipe. It returns how many lines it skipped.
func PumpLines(r io.Reader, max int, fn func(string)) (skipped int) {
	br := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > max+1 { // +1: the newline doesn't count
				tooLong, line = true, line[:0]
			} else {
				line = append(line, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue // the line goes on
		}
		switch {
		case tooLong:
			skipped++
		case err == nil || len(line) > 0: // a last line without a newline counts too
			line = bytes.TrimSuffix(line, []byte("\n"))
			line = bytes.TrimSuffix(line, []byte("\r"))
			fn(string(line))
		}
		line, tooLong = line[:0], false
		if err != nil {
			return skipped
		}
	}
}
