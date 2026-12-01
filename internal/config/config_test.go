package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigUsesDefaultsAndCLIOverrides(t *testing.T) {
	workingDirectory := t.TempDir()
	settings, err := Load([]string{"-listen", "127.0.0.1:9000"}, workingDirectory)
	if err != nil {
		t.Fatalf("Load returned an error: %v", err)
	}

	if settings.Listen != "127.0.0.1:9000" {
		t.Fatalf("unexpected listen address: %q", settings.Listen)
	}
	if settings.ISODir != filepath.Join(workingDirectory, "iso") {
		t.Fatalf("unexpected ISO directory: %q", settings.ISODir)
	}
	if settings.DiskDir != filepath.Join(workingDirectory, "disk") {
		t.Fatalf("unexpected disk directory: %q", settings.DiskDir)
	}
	if settings.StateDir != filepath.Join(workingDirectory, "state") || settings.RunDir != filepath.Join(workingDirectory, "run") {
		t.Fatalf("unexpected state/run directories: %q %q", settings.StateDir, settings.RunDir)
	}
	if settings.XorrisoBinary != "xorriso" {
		t.Fatalf("unexpected xorriso binary: %q", settings.XorrisoBinary)
	}
	if settings.UEFICodePath == "" || settings.UEFIVarsPath == "" {
		t.Fatalf("UEFI firmware defaults are incomplete: code=%q vars=%q", settings.UEFICodePath, settings.UEFIVarsPath)
	}
}

func TestLoadConfigAppliesFileBeforeCLI(t *testing.T) {
	workingDirectory := t.TempDir()
	configPath := filepath.Join(workingDirectory, defaultConfigName)
	contents := []byte(`{"listen":"127.0.0.1:7000","iso_dir":"images","run_dir":"/var/run/app-runner"}`)
	if err := os.WriteFile(configPath, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	settings, err := Load([]string{"-listen", "127.0.0.1:8000"}, workingDirectory)
	if err != nil {
		t.Fatalf("Load returned an error: %v", err)
	}
	if settings.Listen != "127.0.0.1:8000" {
		t.Fatalf("CLI did not override Config file: %q", settings.Listen)
	}
	if settings.ISODir != filepath.Join(workingDirectory, "images") {
		t.Fatalf("Config file ISO directory was not resolved: %q", settings.ISODir)
	}
	if settings.RunDir != "/var/run/app-runner" {
		t.Fatalf("Config file run directory was not applied: %q", settings.RunDir)
	}
}

func TestPrepareDirectoriesCreatesStorage(t *testing.T) {
	workingDirectory := t.TempDir()
	settings := Default(workingDirectory)

	if err := PrepareDirectories(settings); err != nil {
		t.Fatalf("PrepareDirectories returned an error: %v", err)
	}
	for _, directory := range []string{settings.ISODir, settings.DiskDir, settings.StateDir, settings.RunDir} {
		info, err := os.Stat(directory)
		if err != nil || !info.IsDir() {
			t.Fatalf("storage directory was not created: %s", directory)
		}
	}
}

func TestRedfishDefaultsToASecuredBMC(t *testing.T) {
	settings, err := Load(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	redfish := settings.Redfish
	if redfish.Port != 443 || redfish.KCSPrivilege != "Operator" || redfish.HostInterface.InterfaceEnabled ||
		redfish.HostInterface.CredentialBootstrapping.Enabled || redfish.HostInterface.CredentialBootstrapping.EnableAfterReset {
		t.Fatalf("Redfish defaults are not secured: %+v", redfish)
	}
}

func TestRedfishCanBeConfiguredWideOpen(t *testing.T) {
	workingDirectory := t.TempDir()
	contents := []byte(`{"redfish":{"kcs_privilege":"Administrator","host_interface":{"interface_enabled":true,
		"credential_bootstrapping":{"enabled":true,"enable_after_reset":true}}}}`)
	if err := os.WriteFile(filepath.Join(workingDirectory, defaultConfigName), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := Load([]string{"-redfish-port", "8443"}, workingDirectory)
	if err != nil {
		t.Fatal(err)
	}
	redfish := settings.Redfish
	bootstrapping := redfish.HostInterface.CredentialBootstrapping
	if redfish.Port != 8443 || redfish.KCSPrivilege != "Administrator" || !redfish.HostInterface.InterfaceEnabled ||
		!bootstrapping.Enabled || !bootstrapping.EnableAfterReset || bootstrapping.RoleID != "Administrator" {
		t.Fatalf("wide open Redfish settings were not applied: %+v", redfish)
	}
}

func TestRedfishRejectsUnknownPrivileges(t *testing.T) {
	for _, contents := range []string{
		`{"redfish":{"kcs_privilege":"root"}}`,
		`{"redfish":{"host_interface":{"credential_bootstrapping":{"role_id":"God"}}}}`,
		`{"redfish":{"port":0}}`,
	} {
		workingDirectory := t.TempDir()
		if err := os.WriteFile(filepath.Join(workingDirectory, defaultConfigName), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(nil, workingDirectory); err == nil {
			t.Errorf("%s was accepted", contents)
		}
	}
}

func TestURLMediaTuningIsConfigurableAndValidated(t *testing.T) {
	workingDirectory := t.TempDir()
	if err := os.WriteFile(filepath.Join(workingDirectory, defaultConfigName), []byte(`{"url_media":{"readahead_kib":16384,"timeout_seconds":60}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := Load(nil, workingDirectory)
	if err != nil || settings.URLMedia.ReadaheadBytes() != 16<<20 || settings.URLMedia.TimeoutSeconds != 60 {
		t.Fatalf("URL media = %+v, %v", settings.URLMedia, err)
	}
	for _, contents := range []string{`{"url_media":{"timeout_seconds":0}}`, `{"url_media":{"readahead_kib":-1}}`, `{"url_media":{"timeout_seconds":20000}}`} {
		if err := os.WriteFile(filepath.Join(workingDirectory, defaultConfigName), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(nil, workingDirectory); err == nil {
			t.Errorf("%s was accepted", contents)
		}
	}
}
