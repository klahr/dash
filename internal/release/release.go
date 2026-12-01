// Package release names release tags in a project's tag format and works out
// the next version from the tags a repository already has.
//
// A format is literal text around three placeholders: X (major), Y (minor)
// and Z (patch), each exactly once and in that order, e.g. "X.Y.Z",
// "vX.Y.Z", "release-X.Y.Z" or "app/X.Y.Z".
package release

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DefaultFormat is the tag format of a project that hasn't set one.
const DefaultFormat = "X.Y.Z"

// Version is a semantic version: major, minor and patch, and an optional
// pre-release ("rc.1" in 1.4.1-rc.1). Build metadata isn't supported.
type Version struct {
	Major, Minor, Patch int
	// Pre is the pre-release, without its "-": "rc.1", "beta.2"; "" for a
	// final release.
	Pre string
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// IsPre reports whether v is a pre-release (1.4.1-rc.1).
func (v Version) IsPre() bool { return v.Pre != "" }

// Final is v without its pre-release: the release it leads up to.
func (v Version) Final() Version { return Version{Major: v.Major, Minor: v.Minor, Patch: v.Patch} }

// Compare orders versions by semver precedence: -1, 0 or 1. A pre-release
// comes before its final release (1.4.1-rc.1 < 1.4.1), and pre-releases
// compare identifier by identifier (rc.2 < rc.10, beta < rc).
func (v Version) Compare(o Version) int {
	for _, d := range [][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		if d[0] != d[1] {
			return cmpInt(d[0], d[1])
		}
	}
	switch {
	case v.Pre == o.Pre:
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	a, b := strings.Split(v.Pre, "."), strings.Split(o.Pre, ".")
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := comparePreID(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmpInt(len(a), len(b))
}

// comparePreID compares two pre-release identifiers: numbers numerically
// and below words, words in ASCII order.
func comparePreID(a, b string) int {
	na, aNum := numeric(a)
	nb, bNum := numeric(b)
	switch {
	case aNum && bNum:
		return cmpInt(na, nb)
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(a, b)
}

func numeric(s string) (int, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	return atoi(s), true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Less orders versions by semver precedence (see Compare).
func (v Version) Less(o Version) bool { return v.Compare(o) < 0 }

// Bump kinds.
const (
	Patch = "patch"
	Minor = "minor"
	Major = "major"
)

// Bump returns the next version of the given kind (patch, minor or major).
// From a pre-release, a bump that its final release already is gives that
// final release, as npm's semver does: patch of 1.4.1-rc.1 is 1.4.1, minor
// of 1.5.0-rc.1 is 1.5.0, but minor of 1.4.1-rc.1 is 1.5.0.
func (v Version) Bump(kind string) (Version, error) {
	pre := v.Pre != ""
	switch kind {
	case Patch:
		if pre {
			return v.Final(), nil
		}
		return Version{Major: v.Major, Minor: v.Minor, Patch: v.Patch + 1}, nil
	case Minor:
		if pre && v.Patch == 0 {
			return v.Final(), nil
		}
		return Version{Major: v.Major, Minor: v.Minor + 1}, nil
	case Major:
		if pre && v.Minor == 0 && v.Patch == 0 {
			return v.Final(), nil
		}
		return Version{Major: v.Major + 1}, nil
	}
	return v, fmt.Errorf("bump must be %q, %q or %q", Patch, Minor, Major)
}

// FirstPre is the pre-release Dash suggests first for a coming release:
// 1.4.1-rc.1.
const FirstPre = "rc.1"

// NextPre is the pre-release after v, a pre-release: its last number goes
// up (rc.1 → rc.2, beta.9 → beta.10), or ".1" is added when it has none
// (beta → beta.1). For a final release, it is the first pre-release of the
// next patch.
func (v Version) NextPre() Version {
	if v.Pre == "" {
		n, _ := v.Bump(Patch)
		n.Pre = FirstPre
		return n
	}
	ids := strings.Split(v.Pre, ".")
	for i := len(ids) - 1; i >= 0; i-- {
		if n, ok := numeric(ids[i]); ok && n >= 0 {
			ids[i] = strconv.Itoa(n + 1)
			return Version{Major: v.Major, Minor: v.Minor, Patch: v.Patch, Pre: strings.Join(ids, ".")}
		}
	}
	return Version{Major: v.Major, Minor: v.Minor, Patch: v.Patch, Pre: v.Pre + ".1"}
}

// First is the version suggested when a repository has no release tags yet.
var First = Version{Major: 0, Minor: 1, Patch: 0}

// preRe is a semver pre-release: dot-separated identifiers, each a number
// without leading zeros or alphanumerics and hyphens with a non-digit.
const preRe = `(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*`

var versionRe = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(` + preRe + `))?$`)

// ParseVersion reads "1.2.3" or "1.2.3-rc.1" (a leading "v" is allowed).
func ParseVersion(s string) (Version, error) {
	m := versionRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, fmt.Errorf("%q isn't a version like 1.2.3 or 1.2.3-rc.1", s)
	}
	v := Version{atoi(m[1]), atoi(m[2]), atoi(m[3]), m[4]}
	if v.Major < 0 || v.Minor < 0 || v.Patch < 0 {
		return Version{}, fmt.Errorf("%q has a number too large", s)
	}
	return v, nil
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1 // too large; callers reject it
	}
	return n
}

// Format is a parsed tag format.
type Format struct {
	raw                       string
	prefix, sep1, sep2, suffx string
	re                        *regexp.Regexp
}

// ParseFormat checks a tag format and parses it; "" is DefaultFormat.
// Tags in a format may carry a pre-release right after Z: in vX.Y.Z,
// v1.4.1-rc.1 is a pre-release of v1.4.1.
func ParseFormat(s string) (Format, error) {
	if s == "" {
		s = DefaultFormat
	}
	for _, p := range []string{"X", "Y", "Z"} {
		if n := strings.Count(s, p); n != 1 {
			return Format{}, fmt.Errorf("the tag format must contain %s exactly once (X = major, Y = minor, Z = patch)", p)
		}
	}
	x, y, z := strings.Index(s, "X"), strings.Index(s, "Y"), strings.Index(s, "Z")
	if !(x < y && y < z) {
		return Format{}, errors.New("the tag format must have X, Y and Z in that order, like X.Y.Z")
	}
	f := Format{raw: s, prefix: s[:x], sep1: s[x+1 : y], sep2: s[y+1 : z], suffx: s[z+1:]}
	if f.sep1 == "" || f.sep2 == "" {
		return Format{}, errors.New("the tag format needs something between X, Y and Z, like X.Y.Z")
	}
	digit := func(s string) bool { return strings.ContainsAny(s, "0123456789") }
	if digit(f.sep1) || digit(f.sep2) || endsInDigit(f.prefix) || startsWithDigit(f.suffx) {
		return Format{}, errors.New("the tag format can't have a digit next to X, Y or Z or between them")
	}
	if err := CheckRefName(f.Render(Version{Major: 1, Minor: 2, Patch: 3})); err != nil {
		return Format{}, fmt.Errorf("the tag format doesn't make a valid git tag name: %w", err)
	}
	f.re = regexp.MustCompile("^" + regexp.QuoteMeta(f.prefix) + `(0|[1-9]\d*)` + regexp.QuoteMeta(f.sep1) +
		`(0|[1-9]\d*)` + regexp.QuoteMeta(f.sep2) + `(0|[1-9]\d*)` + `(?:-(` + preRe + `))?` + regexp.QuoteMeta(f.suffx) + "$")
	return f, nil
}

func endsInDigit(s string) bool     { return s != "" && s[len(s)-1] >= '0' && s[len(s)-1] <= '9' }
func startsWithDigit(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

// String is the format as written.
func (f Format) String() string { return f.raw }

// Render names the tag of version v; its pre-release goes right after the
// patch number ("v1.4.1-rc.1" in vX.Y.Z).
func (f Format) Render(v Version) string {
	pre := ""
	if v.Pre != "" {
		pre = "-" + v.Pre
	}
	return f.prefix + strconv.Itoa(v.Major) + f.sep1 + strconv.Itoa(v.Minor) + f.sep2 + strconv.Itoa(v.Patch) + pre + f.suffx
}

// Parse reads the version out of a tag in this format; ok is false for tags
// in another format.
func (f Format) Parse(tag string) (v Version, ok bool) {
	if f.re == nil {
		return v, false
	}
	m := f.re.FindStringSubmatch(tag)
	if m == nil {
		return v, false
	}
	v = Version{atoi(m[1]), atoi(m[2]), atoi(m[3]), m[4]}
	return v, v.Major >= 0 && v.Minor >= 0 && v.Patch >= 0
}

// IsPre reports whether tag is a pre-release tag in this format.
func (f Format) IsPre(tag string) bool {
	v, ok := f.Parse(tag)
	return ok && v.IsPre()
}

// Tag is a release tag and its version.
type Tag struct {
	Name    string  `json:"name"`
	Version Version `json:"-"`
}

// Latest is the tag with the highest version among tags in this format
// (others are ignored), pre-releases included; ok is false when there is
// none.
func (f Format) Latest(tags []string) (latest Tag, ok bool) {
	return f.latest(tags, true)
}

// LatestFinal is Latest without the pre-releases.
func (f Format) LatestFinal(tags []string) (latest Tag, ok bool) {
	return f.latest(tags, false)
}

func (f Format) latest(tags []string, pre bool) (latest Tag, ok bool) {
	for _, t := range tags {
		v, match := f.Parse(t)
		if match && (pre || !v.IsPre()) && (!ok || latest.Version.Less(v)) {
			latest, ok = Tag{t, v}, true
		}
	}
	return latest, ok
}

// Previous is the release before v: the highest-versioned tag in this
// format among tags that is lower than v. Before a final release that is
// the previous final release (1.4.0 before 1.4.1, not 1.4.1-rc.2), so its
// notes cover all of it; before a pre-release, any lower tag.
func (f Format) Previous(tags []string, v Version) (prev Tag, ok bool) {
	for _, t := range tags {
		tv, match := f.Parse(t)
		if match && tv.Less(v) && (v.IsPre() || !tv.IsPre()) && (!ok || prev.Version.Less(tv)) {
			prev, ok = Tag{t, tv}, true
		}
	}
	return prev, ok
}

// Suggestions are the next tags to offer: the next patch, minor and major
// release after the latest tag, or First for a repository without one, and
// the pre-releases of each (rc.1). When the latest tag is a pre-release,
// Next and Final are its next pre-release and its final release, and a bump
// that is Final is left out.
type Suggestions struct {
	Latest string `json:"latest,omitempty"` // "" when there is no release tag yet
	Patch  string `json:"patch,omitempty"`
	Minor  string `json:"minor,omitempty"`
	Major  string `json:"major,omitempty"`
	First  string `json:"first,omitempty"` // set instead of the bumps when there is no tag yet

	// The first pre-release (-rc.1) of Patch, Minor, Major and First.
	PrePatch string `json:"pre_patch,omitempty"`
	PreMinor string `json:"pre_minor,omitempty"`
	PreMajor string `json:"pre_major,omitempty"`
	PreFirst string `json:"pre_first,omitempty"`

	// Next is the pre-release after Latest, and Final the release Latest
	// leads up to, when Latest is a pre-release (1.4.1-rc.2 and 1.4.1
	// after 1.4.1-rc.1).
	Next  string `json:"next,omitempty"`
	Final string `json:"final,omitempty"`
	// LatestFinal is the latest final release, when Latest is a
	// pre-release: Final's release notes start after it.
	LatestFinal string `json:"latest_final,omitempty"`
}

// Suggest works out the Suggestions from a repository's tags.
func (f Format) Suggest(tags []string) Suggestions {
	latest, ok := f.Latest(tags)
	if !ok {
		return Suggestions{First: f.Render(First), PreFirst: f.Render(withPre(First))}
	}
	s := Suggestions{Latest: latest.Name}
	if latest.Version.IsPre() {
		final := latest.Version.Final()
		s.Next, s.Final = f.Render(latest.Version.NextPre()), f.Render(final)
		if lf, ok := f.LatestFinal(tags); ok {
			s.LatestFinal = lf.Name
		}
	}
	bump := func(kind string) (tag, pre string) {
		v, _ := latest.Version.Bump(kind)
		if latest.Version.IsPre() && v == latest.Version.Final() {
			return "", "" // Final and Next offer these
		}
		return f.Render(v), f.Render(withPre(v))
	}
	s.Patch, s.PrePatch = bump(Patch)
	s.Minor, s.PreMinor = bump(Minor)
	s.Major, s.PreMajor = bump(Major)
	return s
}

func withPre(v Version) Version {
	v.Pre = FirstPre
	return v
}

// Resolve picks the tag to create: an explicit version ("1.4.0",
// "1.4.1-rc.1" or a tag in the format), or a bump of the latest tag (the
// first release when there is none).
func (f Format) Resolve(tags []string, version, bump string) (Tag, error) {
	version = strings.TrimSpace(version)
	switch {
	case version != "" && bump != "":
		return Tag{}, errors.New("give a version or a bump, not both")
	case version != "":
		if v, ok := f.Parse(version); ok {
			return Tag{version, v}, nil
		}
		if v, err := ParseVersion(version); err == nil {
			if strings.HasPrefix(version, "v") {
				// A "v" the format doesn't have: say so rather than drop it.
				return Tag{}, errors.New(f.VPrefixHint(version, v))
			}
			return Tag{f.Render(v), v}, nil
		}
		return Tag{}, fmt.Errorf("%q doesn't match the tag format %s (or a version like 1.2.3 or 1.2.3-rc.1)", version, f.raw)
	case bump == "":
		return Tag{}, errors.New("give a version or a bump (patch, minor or major)")
	}
	latest, ok := f.Latest(tags)
	if !ok {
		if _, err := First.Bump(bump); err != nil {
			return Tag{}, err
		}
		return Tag{f.Render(First), First}, nil
	}
	v, err := latest.Version.Bump(bump)
	if err != nil {
		return Tag{}, err
	}
	return Tag{f.Render(v), v}, nil
}

// VPrefixHint explains why tag, a version with a leading "v" such as
// "v1.2.3", isn't a tag in this format, and what to do instead.
func (f Format) VPrefixHint(tag string, v Version) string {
	msg := fmt.Sprintf("%s isn't in the project's tag format %s: give %s", tag, f.raw, f.Render(v))
	if f.prefix == "" {
		return msg + ", or set the tag format to v" + f.raw + " in Project settings → Deploy"
	}
	return msg + ", or change the tag format in Project settings → Deploy"
}

// Earliest is the release among tags in this format (others are ignored)
// that first shipped a commit, when tags are the releases that contain it:
// the lowest final release, or the lowest pre-release when no final release
// has it yet. ok is false when there is none.
func (f Format) Earliest(tags []string) (first Tag, ok bool) {
	for _, t := range tags {
		v, match := f.Parse(t)
		if !match {
			continue
		}
		better := !ok || (first.Version.IsPre() && !v.IsPre()) ||
			(first.Version.IsPre() == v.IsPre() && v.Less(first.Version))
		if better {
			first, ok = Tag{t, v}, true
		}
	}
	return first, ok
}

// SortTags orders the tags in this format by version, highest first (a
// pre-release after its final release).
func (f Format) SortTags(tags []string) []Tag {
	var out []Tag
	for _, t := range tags {
		if v, ok := f.Parse(t); ok {
			out = append(out, Tag{t, v})
		}
	}
	slices.SortFunc(out, func(a, b Tag) int {
		if c := b.Version.Compare(a.Version); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// CheckRefName applies git's rules for a ref name (git check-ref-format) to
// the tag name, as refs/tags/<name>.
func CheckRefName(name string) error {
	bad := func(why string) error { return fmt.Errorf("%q %s", name, why) }
	switch {
	case name == "":
		return errors.New("the tag name is empty")
	case name == "@":
		return bad("is not allowed")
	case strings.HasPrefix(name, "-"):
		return bad("can't start with -")
	case strings.HasSuffix(name, "/") || strings.HasPrefix(name, "/"):
		return bad("can't start or end with /")
	case strings.HasSuffix(name, "."):
		return bad("can't end with .")
	case strings.Contains(name, ".."):
		return bad("can't contain ..")
	case strings.Contains(name, "//"):
		return bad("can't contain //")
	case strings.Contains(name, "@{"):
		return bad("can't contain @{")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(" ~^:?*[\\", r) {
			return bad(fmt.Sprintf("can't contain %q", r))
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return bad("can't have a part starting with .")
		}
		if strings.HasSuffix(part, ".lock") {
			return bad("can't have a part ending in .lock")
		}
	}
	return nil
}
