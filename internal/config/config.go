// Package config loads App Runner settings and derives the on-disk
// locations of everything the application owns.
package config

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const defaultConfigName = "app-runner.json"

// Config describes where App Runner listens and where it keeps its files.
//
// ISODir holds installer ISOs and cloud images, DiskDir holds virtual machine
// disk images, StateDir holds application state (VM definitions, DHCP leases,
// firmware variable stores, generated cloud-init media, recovery records), and
// RunDir holds runtime sockets. Only ISODir and DiskDir are exposed as
// operator-browsable storage.
type Config struct {
	Listen        string `json:"listen"`
	ISODir        string `json:"iso_dir"`
	DiskDir       string `json:"disk_dir"`
	StateDir      string `json:"state_dir"`
	RunDir        string `json:"run_dir"`
	QEMUBinary    string `json:"qemu_binary"`
	QEMUImgBinary string `json:"qemu_img_binary"`
	XorrisoBinary string `json:"xorriso_binary"`
	UEFICodePath  string `json:"uefi_code_path"`
	UEFIVarsPath  string `json:"uefi_vars_path"`
	// Redfish configures the Redfish service each virtual BMC serves next
	// to IPMI.
	Redfish Redfish `json:"redfish"`
	// URLMedia tunes how QEMU streams CD-ROM media from URLs.
	URLMedia URLMedia `json:"url_media"`
}

// URLMedia tunes QEMU's curl block driver for CD-ROM media streamed from a
// URL. ReadaheadKiB is how much extra data each request fetches; with the
// CD-ROM controller limited to one command at a time (see the qemu
// package), 4 MiB keeps sequential reads fast. QEMU's default is 256 KiB.
// TimeoutSeconds bounds each HTTP request, so a server that stops
// answering produces I/O errors instead of a hung guest.
type URLMedia struct {
	ReadaheadKiB   int `json:"readahead_kib"`
	TimeoutSeconds int `json:"timeout_seconds"`
}

// ReadaheadBytes is the readahead in bytes, as QEMU takes it.
func (u URLMedia) ReadaheadBytes() int {
	return u.ReadaheadKiB * 1024
}

func (u URLMedia) validate() error {
	// QEMU requires a multiple of 512 bytes, which whole KiB always are,
	// and rejects requests too large for its 32-bit range arithmetic.
	if u.ReadaheadKiB < 0 || u.ReadaheadKiB > 256*1024 {
		return fmt.Errorf("url_media.readahead_kib must be between 0 and 262144")
	}
	// QEMU's curl driver accepts at most 10000 seconds.
	if u.TimeoutSeconds < 1 || u.TimeoutSeconds > 10000 {
		return fmt.Errorf("url_media.timeout_seconds must be between 1 and 10000")
	}
	return nil
}

// Redfish configures the virtual BMCs' Redfish service. Port is the HTTPS
// port on each BMC address. HostInterface and KCSPrivilege are reported
// read-only, as a real BMC reports the in-band paths by which the host OS
// can reach it, so a lab can present a "secured" BMC (the default: host
// interface off, KCS at Operator) or a "wide open" one.
type Redfish struct {
	Port          int                  `json:"port"`
	HostInterface RedfishHostInterface `json:"host_interface"`
	KCSPrivilege  string               `json:"kcs_privilege"`
}

type RedfishHostInterface struct {
	InterfaceEnabled        bool                           `json:"interface_enabled"`
	CredentialBootstrapping RedfishCredentialBootstrapping `json:"credential_bootstrapping"`
}

type RedfishCredentialBootstrapping struct {
	Enabled          bool   `json:"enabled"`
	EnableAfterReset bool   `json:"enable_after_reset"`
	RoleID           string `json:"role_id"`
}

// KCSPrivileges are the privilege levels a Supermicro BMC's KCS control
// offers the host OS.
var KCSPrivileges = []string{"Administrator", "Operator", "User", "Callback", "Disabled"}

// RedfishRoles are the standard Redfish roles credential bootstrapping can
// grant.
var RedfishRoles = []string{"Administrator", "Operator", "ReadOnly"}

func (r Redfish) validate() error {
	if r.Port < 1 || r.Port > 65535 {
		return fmt.Errorf("redfish.port must be between 1 and 65535")
	}
	if !slices.Contains(KCSPrivileges, r.KCSPrivilege) {
		return fmt.Errorf("redfish.kcs_privilege must be one of %s", strings.Join(KCSPrivileges, ", "))
	}
	if !slices.Contains(RedfishRoles, r.HostInterface.CredentialBootstrapping.RoleID) {
		return fmt.Errorf("redfish.host_interface.credential_bootstrapping.role_id must be one of %s", strings.Join(RedfishRoles, ", "))
	}
	return nil
}

func Default(workingDirectory string) Config {
	uefiCodePath, uefiVarsPath := defaultUEFIFirmwarePaths()
	return Config{
		Listen:        "127.0.0.1:8080",
		ISODir:        filepath.Join(workingDirectory, "iso"),
		DiskDir:       filepath.Join(workingDirectory, "disk"),
		StateDir:      filepath.Join(workingDirectory, "state"),
		RunDir:        filepath.Join(workingDirectory, "run"),
		QEMUBinary:    "qemu-system-x86_64",
		QEMUImgBinary: "qemu-img",
		XorrisoBinary: "xorriso",
		UEFICodePath:  uefiCodePath,
		UEFIVarsPath:  uefiVarsPath,
		URLMedia:      URLMedia{ReadaheadKiB: 4096, TimeoutSeconds: 30},
		Redfish: Redfish{
			Port:         443,
			KCSPrivilege: "Operator",
			HostInterface: RedfishHostInterface{
				CredentialBootstrapping: RedfishCredentialBootstrapping{RoleID: "Administrator"},
			},
		},
	}
}

func defaultUEFIFirmwarePaths() (string, string) {
	candidates := [][2]string{
		{"/usr/share/edk2/x64/OVMF_CODE.4m.fd", "/usr/share/edk2/x64/OVMF_VARS.4m.fd"},
		{"/usr/share/OVMF/OVMF_CODE_4M.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},
		{"/usr/share/OVMF/OVMF_CODE.fd", "/usr/share/OVMF/OVMF_VARS.fd"},
	}
	for _, candidate := range candidates {
		if RegularFile(candidate[0]) && RegularFile(candidate[1]) {
			return candidate[0], candidate[1]
		}
	}
	return candidates[0][0], candidates[0][1]
}

func RegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func Load(args []string, workingDirectory string) (Config, error) {
	settings := Default(workingDirectory)
	configPath, explicitlyConfigured, err := findConfigPath(args, workingDirectory)
	if err != nil {
		return Config{}, err
	}

	if err := readConfigFile(configPath, &settings); err != nil {
		if explicitlyConfigured || !errors.Is(err, os.ErrNotExist) {
			return Config{}, err
		}
	}

	flags := flag.NewFlagSet("app-runner", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.String("Config", configPath, "path to the JSON configuration file")
	flags.StringVar(&settings.Listen, "listen", settings.Listen, "HTTP listen address")
	flags.StringVar(&settings.ISODir, "iso-dir", settings.ISODir, "directory containing ISO images")
	flags.StringVar(&settings.DiskDir, "disk-dir", settings.DiskDir, "directory containing VM disk images")
	flags.StringVar(&settings.StateDir, "state-dir", settings.StateDir, "directory containing application state")
	flags.StringVar(&settings.RunDir, "run-dir", settings.RunDir, "directory containing runtime sockets")
	flags.StringVar(&settings.QEMUBinary, "qemu", settings.QEMUBinary, "QEMU system binary")
	flags.StringVar(&settings.QEMUImgBinary, "qemu-img", settings.QEMUImgBinary, "qemu-img binary")
	flags.StringVar(&settings.XorrisoBinary, "xorriso", settings.XorrisoBinary, "xorriso binary used to build cloud-init ISO images")
	flags.StringVar(&settings.UEFICodePath, "uefi-code", settings.UEFICodePath, "read-only OVMF UEFI code image")
	flags.StringVar(&settings.UEFIVarsPath, "uefi-vars", settings.UEFIVarsPath, "OVMF UEFI variable store template")
	flags.IntVar(&settings.Redfish.Port, "redfish-port", settings.Redfish.Port, "HTTPS port of each virtual BMC's Redfish service")
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	if err := settings.Redfish.validate(); err != nil {
		return Config{}, err
	}
	if err := settings.URLMedia.validate(); err != nil {
		return Config{}, err
	}

	settings.ISODir = absoluteFrom(workingDirectory, settings.ISODir)
	settings.DiskDir = absoluteFrom(workingDirectory, settings.DiskDir)
	settings.StateDir = absoluteFrom(workingDirectory, settings.StateDir)
	settings.RunDir = absoluteFrom(workingDirectory, settings.RunDir)
	settings.UEFICodePath = absoluteFrom(workingDirectory, settings.UEFICodePath)
	settings.UEFIVarsPath = absoluteFrom(workingDirectory, settings.UEFIVarsPath)
	return settings, nil
}

func findConfigPath(args []string, workingDirectory string) (string, bool, error) {
	path := filepath.Join(workingDirectory, defaultConfigName)
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "-Config" || argument == "--Config" {
			if index+1 >= len(args) {
				return "", true, errors.New("-Config requires a path")
			}
			return absoluteFrom(workingDirectory, args[index+1]), true, nil
		}
		if value, found := strings.CutPrefix(argument, "-Config="); found {
			return absoluteFrom(workingDirectory, value), true, nil
		}
		if value, found := strings.CutPrefix(argument, "--Config="); found {
			return absoluteFrom(workingDirectory, value), true, nil
		}
	}
	return path, false, nil
}

func readConfigFile(path string, target *Config) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode Config %s: %w", path, err)
	}
	return nil
}

func absoluteFrom(workingDirectory, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(workingDirectory, path)
}

func PrepareDirectories(settings Config) error {
	for _, directory := range []string{settings.ISODir, settings.DiskDir, settings.StateDir, settings.RunDir} {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			return fmt.Errorf("create directory %s: %w", directory, err)
		}
	}
	return nil
}

// vmStateDir is the per-VM directory for firmware variables and generated media.
func (c Config) VMStateDir(id string) string {
	return filepath.Join(c.StateDir, "vms", id)
}

// vmDiskPath is the qcow2 image for one of a VM's disks.
func (c Config) VMDiskPath(vmID, diskID string) string {
	return filepath.Join(c.DiskDir, vmID+"-"+diskID+".qcow2")
}

func (c Config) VMUEFIVarsPath(id string) string {
	return filepath.Join(c.VMStateDir(id), "uefi-vars.fd")
}

func (c Config) CloudInitISOPath(id string) string {
	return filepath.Join(c.VMStateDir(id), "cloud-init.iso")
}

// SerialLogPath is the append-only log of a VM's serial output for its
// current run; earlier logs are kept alongside with .1 to .3 suffixes. It is
// application state, so it survives restarts and is removed with the VM.
func (c Config) SerialLogPath(id string) string {
	return filepath.Join(c.VMStateDir(id), "serial.log")
}

// RedfishTLSPath holds the self-signed certificate and key every virtual
// BMC's Redfish service presents, generated on first use.
func (c Config) RedfishTLSPath() string {
	return filepath.Join(c.StateDir, "redfish-tls.pem")
}

func (c Config) QMPSocketPath(id string) string {
	return filepath.Join(c.RunDir, id+".qmp.sock")
}

func (c Config) VNCSocketPath(id string) string {
	return filepath.Join(c.RunDir, id+".vnc.sock")
}

func (c Config) SerialSocketPath(id string) string {
	return filepath.Join(c.RunDir, id+".serial.sock")
}

func (c Config) ISOPath(name string) string {
	return filepath.Join(c.ISODir, name)
}
