package fsutil

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ParseEnv reads KEY=VALUE lines from r and returns the pairs in order.
// Blank lines and # comments are skipped; an "export " before the key, and
// matching single or double quotes around the value, are allowed. A key is
// letters, digits and underscores, not starting with a digit. A line that
// isn't KEY=VALUE is an error naming its line number, or is skipped when
// skipBad is set. Lines may be up to 1 MiB long (a PEM key fits).
func ParseEnv(r io.Reader, skipBad bool) ([][2]string, error) {
	var out [][2]string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || !ValidEnvKey(k) {
			if skipBad {
				continue
			}
			return nil, fmt.Errorf("line %d: want KEY=VALUE", n)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out = append(out, [2]string{k, v})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidEnvKey reports whether k is a usable environment variable name:
// letters, digits and underscores, not starting with a digit.
func ValidEnvKey(k string) bool {
	if k == "" || k[0] >= '0' && k[0] <= '9' {
		return false
	}
	for _, c := range k {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
