package validate

import (
	"errors"
	"strings"
	"testing"
)

func TestDNSLabelRejectsInvalidLabels(t *testing.T) {
	for _, invalid := range []string{"", "has space", "-leading", "trailing-", "under_score"} {
		if err := DNSLabel(invalid); err == nil {
			t.Errorf("invalid DNS label %q was accepted", invalid)
		}
	}
	for _, valid := range []string{"a", "web-01", "K8S"} {
		if err := DNSLabel(valid); err != nil {
			t.Errorf("valid DNS label %q was rejected: %v", valid, err)
		}
	}
}

func TestInterfaceNameRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", "lo", "bridge with spaces", "this-name-is-far-too-long"} {
		if err := InterfaceName(name); err == nil {
			t.Errorf("expected interface name %q to be rejected", name)
		}
	}
	if err := InterfaceName("br0"); err != nil {
		t.Errorf("br0 was rejected: %v", err)
	}
}

func TestFieldErrorIsMatchable(t *testing.T) {
	err := Field("name", "a name is required")
	var fieldErr *FieldError
	if !errors.As(err, &fieldErr) || fieldErr.Field != "name" || err.Error() != "name: a name is required" {
		t.Fatalf("unexpected field error: %#v", err)
	}
}

func TestMediaURLAcceptsOnlyHTTPAndHTTPS(t *testing.T) {
	for _, valid := range []string{
		"http://192.0.2.10:8080/ubuntu-24.04.3-live-server-amd64.iso",
		"https://media.example/images/install.iso?token=abc&x=1,2",
		"http://[fd00::1]/a.iso",
	} {
		if err := MediaURL(valid); err != nil {
			t.Errorf("valid media URL %q was rejected: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"", "installer.iso", "/srv/installer.iso", "file:///srv/installer.iso", "ftp://host/a.iso", "nfs://host/a.iso",
		"http://", "http:///a.iso", "https://user:secret@host/a.iso", "http://host/a b.iso", "http://host/a.iso\n",
		"http://host/a.iso#frag", "http://host/" + strings.Repeat("a", MaxMediaURLLength),
	} {
		if err := MediaURL(invalid); err == nil {
			t.Errorf("invalid media URL %q was accepted", invalid)
		}
	}
}

func TestDiskSerial(t *testing.T) {
	for _, valid := range []string{"S", "LAB-OS_0001.a", strings.Repeat("9", MaxDiskSerialLength)} {
		if err := DiskSerial(valid); err != nil {
			t.Errorf("valid serial %q was rejected: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "has space", "a,drive=x", "a=b", strings.Repeat("9", MaxDiskSerialLength+1)} {
		if err := DiskSerial(invalid); err == nil {
			t.Errorf("invalid serial %q was accepted", invalid)
		}
	}
}
