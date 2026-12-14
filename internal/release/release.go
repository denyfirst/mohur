// Package release names Mohur's releases and orders them. A release is
// named vX.Y.Z; anything else, such as "dev", is a development build, which
// is never older or newer than a release.
package release

import (
	"regexp"
	"strconv"
)

// name is a release name: v, then three numbers of at most four digits.
var name = regexp.MustCompile(`^v(\d{1,4})\.(\d{1,4})\.(\d{1,4})$`)

// Is reports whether v is a release name, not a development build.
func Is(v string) bool { return name.MatchString(v) }

// Newer reports whether later is a later release than earlier. Either one
// not a release name makes it false.
func Newer(earlier, later string) bool {
	a, okA := parse(earlier)
	b, okB := parse(later)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if b[i] != a[i] {
			return b[i] > a[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	m := name.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}
