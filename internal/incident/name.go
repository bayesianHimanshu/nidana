package incident

import (
	"fmt"
	"regexp"
)

// serviceName matches the service names we accept. A name ends up inside
// queries for other systems and in the name of a folder, so characters with a
// special meaning there, such as ^, a quote or a slash, are refused.
var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckServiceName returns an error if name cannot be a service's name. It
// does not check that the service exists.
func CheckServiceName(name string) error {
	if !serviceName.MatchString(name) {
		return fmt.Errorf("service %q is not a valid name; use letters, digits, dots, dashes and underscores", name)
	}
	return nil
}
