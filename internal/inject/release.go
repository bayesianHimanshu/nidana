package inject

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
)

// commitTag matches the tags that "make images" gives.
var commitTag = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// commitAndTag returns the commit and the image tag of the fault's release, for a
// service that now runs an image with the tag current.
//
// The commit is made up, but the same input always gives the same one.
// scripts/fault-image.sh works it out in the same way, and a test checks that
// both agree. The tag is the start of the commit, as for a real release.
func (f Fault) commitAndTag(current string) (commit, tag string, err error) {
	if !commitTag.MatchString(current) {
		return "", "", fmt.Errorf("the tag of %s is %q, which is not a commit", f.Service, current)
	}
	h := sha1.New() // not for security: Git's commits are SHA-1 too, so it has the right length
	h.Write([]byte(current + "\n"))
	h.Write(f.patch)
	commit = hex.EncodeToString(h.Sum(nil))
	return commit, commit[:len(current)], nil
}
