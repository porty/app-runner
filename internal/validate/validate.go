// Package validate holds input validation shared across App Runner's
// subsystems and the field-level error type the API maps to invalid
// argument responses.
package validate

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// FieldError reports that one named request field is invalid.
type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// Field builds a FieldError.
func Field(field, message string) error {
	return &FieldError{Field: field, Message: message}
}

var interfaceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

// InterfaceName checks that a name can be used for a Linux network
// interface that App Runner manages.
func InterfaceName(name string) error {
	if !interfaceNamePattern.MatchString(name) {
		return errors.New("must be 1-15 characters using letters, numbers, dot, underscore, or hyphen")
	}
	if name == "lo" {
		return errors.New("loopback cannot be used as a bridge or bridge member")
	}
	return nil
}

// DNSLabel checks that a value is a valid DNS hostname label, which VM
// names must be so Auto DNS can publish them.
func DNSLabel(label string) error {
	if len(label) == 0 || len(label) > 63 {
		return errors.New("must contain between 1 and 63 characters")
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return errors.New("must not begin or end with a hyphen")
	}
	for _, character := range label {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '-' {
			continue
		}
		return errors.New("must use only letters, numbers, and interior hyphens")
	}
	return nil
}

// MaxDiskSerialLength is the length of the NVMe Identify Controller serial
// number field, the shortest serial any App Runner disk bus carries.
const MaxDiskSerialLength = 20

var diskSerialPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// DiskSerial checks a disk serial number. Serials are limited to characters
// that survive both the QEMU command line and udev's /dev/disk/by-id names.
func DiskSerial(serial string) error {
	if len(serial) == 0 || len(serial) > MaxDiskSerialLength {
		return fmt.Errorf("must contain between 1 and %d characters", MaxDiskSerialLength)
	}
	if !diskSerialPattern.MatchString(serial) {
		return errors.New("must use only letters, numbers, dot, underscore, or hyphen")
	}
	return nil
}

// MaxMediaURLLength bounds a streamed media URL.
const MaxMediaURLLength = 2048

// MediaURL checks a URL that CD-ROM media is streamed from. Only http and
// https are accepted, as a BMC's virtual media accepts, and credentials are
// refused so they are never stored in VM definitions.
func MediaURL(raw string) error {
	if len(raw) > MaxMediaURLLength {
		return fmt.Errorf("must not exceed %d characters", MaxMediaURLLength)
	}
	for _, character := range raw {
		if character <= ' ' || character == 0x7f {
			return errors.New("must not contain spaces or control characters")
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return errors.New("must be a valid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("must be an http or https URL")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return errors.New("must name a host")
	}
	if parsed.User != nil {
		return errors.New("must not contain a user name or password")
	}
	if parsed.Fragment != "" || strings.HasSuffix(raw, "#") {
		return errors.New("must not contain a fragment")
	}
	return nil
}
