package redfish

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roflware/app-runner/internal/config"
	"github.com/roflware/app-runner/internal/vm"
	"github.com/roflware/app-runner/internal/vm/vmtest"
)

const (
	testUser     = "ADMIN"
	testPassword = "lab-secret"
	mediaURL     = "http://media.example/ubuntu-24.04-live-server-amd64.iso"
)

// fakeBMC lets the VM manager accept an IPMI configuration without
// listeners.
type fakeBMC struct{}

func (fakeBMC) Configure(vm.VirtualMachine) error { return nil }
func (fakeBMC) Disable(vm.VirtualMachine)         {}
func (fakeBMC) Status(string) (bool, string)      { return true, "" }

type lab struct {
	t          *testing.T
	manager    *vm.Manager
	hypervisor *vmtest.FakeHypervisor
	server     *httptest.Server
	vmID       string
}

// newLab serves the Redfish service of a UEFI VM with one disk and the
// given number of empty CD-ROM drives.
func newLab(t *testing.T, cdroms int, settings config.Redfish) *lab {
	t.Helper()
	directories := config.Default(t.TempDir())
	directories.UEFICodePath = filepath.Join(t.TempDir(), "OVMF_CODE.fd")
	directories.UEFIVarsPath = filepath.Join(t.TempDir(), "OVMF_VARS.fd")
	for _, path := range []string{directories.UEFICodePath, directories.UEFIVarsPath} {
		if err := os.WriteFile(path, []byte("firmware"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.PrepareDirectories(directories); err != nil {
		t.Fatal(err)
	}
	hypervisor := vmtest.NewFakeHypervisor()
	manager, err := vm.NewManager(vm.ManagerOptions{
		Settings: directories, Store: &vmtest.MemoryStore{}, Hypervisor: hypervisor, Capabilities: vmtest.Capabilities,
		ProbeMediaURL: vmtest.ProbeMediaURL,
		Now:           func() time.Time { return time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.SetIPMIController(fakeBMC{})
	options := vm.CreateOptions{
		Name: "metal", CPUs: 2, MemoryMiB: 2048, Firmware: vm.FirmwareUEFI,
		Disks: []vm.DiskSpec{{SizeGiB: 20, Bus: vm.DiskBusNVMe, Serial: "LAB-OS-0001"}},
	}
	for range cdroms {
		options.CDROMs = append(options.CDROMs, vm.CDROMSpec{})
	}
	machine, err := manager.Create(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ConfigureIPMI(machine.ID, vm.IPMIConfig{
		Enabled: true, BridgeName: "mgmt0", Address: "10.0.20.10", Username: testUser, Password: testPassword,
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(NewService(manager, machine.ID, settings))
	t.Cleanup(server.Close)
	return &lab{t: t, manager: manager, hypervisor: hypervisor, server: server, vmID: machine.ID}
}

func secured() config.Redfish {
	return config.Default("").Redfish
}

type response struct {
	status int
	header http.Header
	body   map[string]any
}

func (l *lab) do(method, path string, body any, authenticate bool) response {
	l.t.Helper()
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			l.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, l.server.URL+path, reader)
	if err != nil {
		l.t.Fatal(err)
	}
	if authenticate {
		request.SetBasicAuth(testUser, testPassword)
	}
	if reader != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	result, err := http.DefaultClient.Do(request)
	if err != nil {
		l.t.Fatal(err)
	}
	defer result.Body.Close()
	decoded := map[string]any{}
	raw, _ := io.ReadAll(result.Body)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			l.t.Fatalf("%s %s returned non-JSON %q", method, path, raw)
		}
	}
	return response{status: result.StatusCode, header: result.Header, body: decoded}
}

func (l *lab) get(path string) map[string]any {
	l.t.Helper()
	result := l.do(http.MethodGet, path, nil, true)
	if result.status != http.StatusOK {
		l.t.Fatalf("GET %s = %d %v", path, result.status, result.body)
	}
	return result.body
}

func (l *lab) machine() vm.VirtualMachine {
	l.t.Helper()
	machine, err := l.manager.Get(l.vmID)
	if err != nil {
		l.t.Fatal(err)
	}
	return machine
}

// expectError checks a Redfish error response's status and message ID.
func expectError(t *testing.T, result response, status int, messageID string) {
	t.Helper()
	if result.status != status {
		t.Fatalf("status = %d, want %d: %v", result.status, status, result.body)
	}
	failure, _ := result.body["error"].(map[string]any)
	info, _ := failure["@Message.ExtendedInfo"].([]any)
	if failure == nil || len(info) == 0 || !strings.HasSuffix(failure["code"].(string), messageID) {
		t.Fatalf("error body = %v, want message %s", result.body, messageID)
	}
	if first, _ := info[0].(map[string]any); !strings.HasSuffix(first["MessageId"].(string), messageID) {
		t.Fatalf("extended info = %v, want message %s", info, messageID)
	}
}

func boot(body map[string]any) (string, string, string) {
	boot := body["Boot"].(map[string]any)
	return boot["BootSourceOverrideEnabled"].(string), boot["BootSourceOverrideTarget"].(string), boot["BootSourceOverrideMode"].(string)
}

func TestRedfishRequiresTheBMCCredentials(t *testing.T) {
	lab := newLab(t, 1, secured())
	for _, path := range []string{"/redfish/v1/Systems/1", "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1", "/redfish/v1/nothing"} {
		result := lab.do(http.MethodGet, path, nil, false)
		expectError(t, result, http.StatusUnauthorized, "NoValidSession")
		if !strings.HasPrefix(result.header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("%s: 401 without a Basic challenge: %v", path, result.header)
		}
	}
	request, _ := http.NewRequest(http.MethodPost, lab.server.URL+"/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", strings.NewReader(`{"ResetType":"On"}`))
	request.SetBasicAuth(testUser, "wrong")
	result, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != http.StatusUnauthorized || vm.IsActive(lab.machine()) {
		t.Fatalf("a wrong password was accepted: %d", result.StatusCode)
	}
	// The service root is readable without credentials, as Redfish requires.
	root := lab.do(http.MethodGet, "/redfish/v1/", nil, false)
	if root.status != http.StatusOK || root.body["RedfishVersion"] != Version || root.body["Vendor"] != "Supermicro" {
		t.Fatalf("service root = %d %v", root.status, root.body)
	}
	if root.header.Get("OData-Version") != "4.0" || !strings.HasPrefix(root.header.Get("Content-Type"), "application/json") {
		t.Fatalf("service root headers = %v", root.header)
	}
}

func TestRedfishServesTheSupermicroResourceTree(t *testing.T) {
	lab := newLab(t, 3, secured())
	systems := lab.get("/redfish/v1/Systems")
	if members := systems["Members"].([]any); len(members) != 1 || members[0].(map[string]any)["@odata.id"] != "/redfish/v1/Systems/1" {
		t.Fatalf("systems = %v", systems)
	}
	system := lab.get("/redfish/v1/Systems/1")
	if system["@odata.type"] != "#ComputerSystem.v1_25_0.ComputerSystem" || system["PowerState"] != "Off" || system["@odata.etag"] == nil {
		t.Fatalf("system = %v", system)
	}
	if enabled, target, mode := boot(system); enabled != "Disabled" || target != "None" || mode != "Legacy" {
		t.Fatalf("default boot override = %s %s %s, want Disabled None Legacy", enabled, target, mode)
	}
	targets := system["Boot"].(map[string]any)["BootSourceOverrideTarget@Redfish.AllowableValues"].([]any)
	for _, target := range []string{"Cd", "UsbCd", "Pxe", "Hdd", "None", "UefiBootNext"} {
		if !slices.Contains(targets, any(target)) {
			t.Errorf("boot target %s is not advertised: %v", target, targets)
		}
	}
	reset := system["Actions"].(map[string]any)["#ComputerSystem.Reset"].(map[string]any)
	if reset["target"] != "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset" || len(reset["ResetType@Redfish.AllowableValues"].([]any)) != 9 {
		t.Fatalf("reset action = %v", reset)
	}
	manager := lab.get("/redfish/v1/Managers/1")
	if manager["FirmwareVersion"] != FirmwareVersion || manager["VirtualMedia"].(map[string]any)["@odata.id"] != "/redfish/v1/Managers/1/VirtualMedia" {
		t.Fatalf("manager = %v", manager)
	}
	media := lab.get("/redfish/v1/Managers/1/VirtualMedia")
	if media["Members@odata.count"].(float64) != 3 {
		t.Fatalf("virtual media collection = %v", media)
	}
	slot := lab.get("/redfish/v1/Managers/1/VirtualMedia/VirtualMedia2")
	actions := slot["Actions"].(map[string]any)
	if slot["Inserted"] != false || slot["Image"] != nil || slot["ConnectedVia"] != "NotConnected" ||
		actions["#VirtualMedia.InsertMedia"].(map[string]any)["target"] != "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia2/Actions/VirtualMedia.InsertMedia" ||
		actions["#VirtualMedia.EjectMedia"].(map[string]any)["target"] != "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia2/Actions/VirtualMedia.EjectMedia" {
		t.Fatalf("empty slot = %v", slot)
	}
	lab.get("/redfish/v1/Managers/1/VirtualMedia/VirtualMedia3/InsertMediaActionInfo")
	lab.get("/redfish/v1/Systems/1/ResetActionInfo")
	expectError(t, lab.do(http.MethodGet, "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia4", nil, true), http.StatusNotFound, "ResourceNotFound")
}

func TestRedfishReportsSecuredHostInterfaceAndKCSByDefault(t *testing.T) {
	lab := newLab(t, 1, secured())
	host := lab.get("/redfish/v1/Managers/1/HostInterfaces/1")
	bootstrapping := host["CredentialBootstrapping"].(map[string]any)
	if host["InterfaceEnabled"] != false || bootstrapping["Enabled"] != false || bootstrapping["EnableAfterReset"] != false {
		t.Fatalf("host interface = %v", host)
	}
	if kcs := lab.get("/redfish/v1/Managers/1/Oem/Supermicro/KCSInterface"); kcs["Privilege"] != "Operator" {
		t.Fatalf("KCS = %v", kcs)
	}
	if members := lab.get("/redfish/v1/Managers/1/HostInterfaces")["Members"].([]any); len(members) != 1 {
		t.Fatalf("host interfaces = %v", members)
	}
	// Both are read-only, as on the hardware for the agent's account.
	expectError(t, lab.do(http.MethodPatch, "/redfish/v1/Managers/1/HostInterfaces/1", map[string]any{"InterfaceEnabled": true}, true),
		http.StatusMethodNotAllowed, "OperationNotAllowed")
}

func TestRedfishCanReportAWideOpenBMC(t *testing.T) {
	settings := secured()
	settings.KCSPrivilege = "Administrator"
	settings.HostInterface = config.RedfishHostInterface{InterfaceEnabled: true, CredentialBootstrapping: config.RedfishCredentialBootstrapping{
		Enabled: true, EnableAfterReset: true, RoleID: "Administrator",
	}}
	lab := newLab(t, 1, settings)
	host := lab.get("/redfish/v1/Managers/1/HostInterfaces/1")
	bootstrapping := host["CredentialBootstrapping"].(map[string]any)
	if host["InterfaceEnabled"] != true || bootstrapping["Enabled"] != true || bootstrapping["EnableAfterReset"] != true || bootstrapping["RoleId"] != "Administrator" {
		t.Fatalf("host interface = %v", host)
	}
	if kcs := lab.get("/redfish/v1/Managers/1/Oem/Supermicro/KCSInterface"); kcs["Privilege"] != "Administrator" {
		t.Fatalf("KCS = %v", kcs)
	}
}

func TestRedfishRejectsWrongMethods(t *testing.T) {
	lab := newLab(t, 1, secured())
	for _, test := range []struct{ method, path, allow string }{
		{http.MethodGet, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", "POST"},
		{http.MethodGet, "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1/Actions/VirtualMedia.InsertMedia", "POST"},
		{http.MethodDelete, "/redfish/v1/Systems/1", "PATCH"},
		{http.MethodPost, "/redfish/v1/Managers/1", "GET"},
	} {
		result := lab.do(test.method, test.path, nil, true)
		expectError(t, result, http.StatusMethodNotAllowed, "OperationNotAllowed")
		if !strings.Contains(result.header.Get("Allow"), test.allow) {
			t.Errorf("%s %s: Allow = %q, want %s", test.method, test.path, result.header.Get("Allow"), test.allow)
		}
	}
}

func TestInsertMediaStreamsTheImageAndEjectRemembersIt(t *testing.T) {
	lab := newLab(t, 1, secured())
	if _, err := lab.manager.Start(lab.vmID); err != nil {
		t.Fatal(err)
	}
	slot := "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1"
	result := lab.do(http.MethodPost, slot+"/Actions/VirtualMedia.InsertMedia", map[string]any{
		"Image": mediaURL, "TransferProtocolType": "HTTP", "TransferMethod": "Stream", "Inserted": true, "WriteProtected": true,
		"UserName": "", "Password": nil,
	}, true)
	if result.status != http.StatusOK {
		t.Fatalf("InsertMedia = %d %v", result.status, result.body)
	}
	if lab.hypervisor.ChangedMedia.URL != mediaURL || lab.machine().CDROMs[0].URL != mediaURL {
		t.Fatalf("the image was not streamed into the CD-ROM: %#v", lab.hypervisor.ChangedMedia)
	}
	media := lab.get(slot)
	if media["Inserted"] != true || media["Image"] != mediaURL || media["ImageName"] != "ubuntu-24.04-live-server-amd64.iso" ||
		media["TransferProtocolType"] != "HTTP" || media["TransferMethod"] != "Stream" || media["ConnectedVia"] != "URI" || media["WriteProtected"] != true {
		t.Fatalf("inserted slot = %v", media)
	}
	// Inserting over inserted media fails until it is ejected.
	expectError(t, lab.do(http.MethodPost, slot+"/Actions/VirtualMedia.InsertMedia", map[string]any{"Image": mediaURL}, true), http.StatusConflict, "ResourceInUse")

	if result := lab.do(http.MethodPost, slot+"/Actions/VirtualMedia.EjectMedia", map[string]any{}, true); result.status != http.StatusOK {
		t.Fatalf("EjectMedia = %d %v", result.status, result.body)
	}
	if lab.hypervisor.ChangedMedia != (vm.MediaSource{}) || lab.machine().CDROMs[0].HasMedia() {
		t.Fatalf("eject left media in the drive: %#v", lab.machine().CDROMs[0])
	}
	media = lab.get(slot)
	if media["Inserted"] != false || media["Image"] != mediaURL || media["ConnectedVia"] != "NotConnected" || media["TransferProtocolType"] != "HTTP" {
		t.Fatalf("ejected slot should remember its image like the real BMC: %v", media)
	}
	// Ejecting an empty slot succeeds; inserting again works.
	if result := lab.do(http.MethodPost, slot+"/Actions/VirtualMedia.EjectMedia", nil, true); result.status != http.StatusOK {
		t.Fatalf("second EjectMedia = %d %v", result.status, result.body)
	}
	if result := lab.do(http.MethodPost, slot+"/Actions/VirtualMedia.InsertMedia", map[string]any{"Image": "https://media.example/wipe.iso"}, true); result.status != http.StatusOK {
		t.Fatalf("reinsert = %d %v", result.status, result.body)
	}
	if media = lab.get(slot); media["Image"] != "https://media.example/wipe.iso" || media["TransferProtocolType"] != "HTTPS" {
		t.Fatalf("reinserted slot = %v", media)
	}
}

func TestInsertMediaRejectsBadInput(t *testing.T) {
	lab := newLab(t, 1, secured())
	action := "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1/Actions/VirtualMedia.InsertMedia"
	for name, test := range map[string]struct {
		body      any
		status    int
		messageID string
	}{
		"missing image":     {map[string]any{"TransferProtocolType": "HTTP"}, 400, "ActionParameterMissing"},
		"file image":        {map[string]any{"Image": "file:///srv/a.iso"}, 400, "ActionParameterValueError"},
		"NFS protocol":      {map[string]any{"Image": mediaURL, "TransferProtocolType": "NFS"}, 400, "ActionParameterValueNotInList"},
		"protocol mismatch": {map[string]any{"Image": mediaURL, "TransferProtocolType": "HTTPS"}, 400, "ActionParameterValueError"},
		"upload method":     {map[string]any{"Image": mediaURL, "TransferMethod": "Upload"}, 400, "ActionParameterValueNotInList"},
		"not inserted":      {map[string]any{"Image": mediaURL, "Inserted": false}, 400, "ActionParameterValueNotInList"},
		"writable":          {map[string]any{"Image": mediaURL, "WriteProtected": false}, 400, "ActionParameterValueNotInList"},
		"image as number":   {map[string]any{"Image": 7}, 400, "ActionParameterValueTypeError"},
		"credentials":       {map[string]any{"Image": mediaURL, "UserName": "u", "Password": "p"}, 400, "ActionParameterValueError"},
		"unknown parameter": {map[string]any{"Image": mediaURL, "MediaType": "CD"}, 400, "ActionParameterUnknown"},
		"malformed JSON":    {`{"Image": `, 400, "MalformedJSON"},
		"unreachable image": {map[string]any{"Image": "http://offline.example/a.iso"}, 400, "GeneralError"},
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, lab.do(http.MethodPost, action, test.body, true), test.status, test.messageID)
			if lab.machine().CDROMs[0].HasMedia() {
				t.Fatal("rejected media was inserted")
			}
		})
	}
	// Slot N is the VM's Nth CD-ROM drive; this VM has only one.
	expectError(t, lab.do(http.MethodPost, "/redfish/v1/Managers/1/VirtualMedia/VirtualMedia2/Actions/VirtualMedia.InsertMedia",
		map[string]any{"Image": mediaURL}, true), http.StatusBadRequest, "ActionNotSupported")
}

func TestBootOverrideSharedWithIPMI(t *testing.T) {
	lab := newLab(t, 1, secured())
	result := lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{
		"BootSourceOverrideEnabled": "Once", "BootSourceOverrideTarget": "UsbCd", "BootSourceOverrideMode": "UEFI",
	}}, true)
	if result.status != http.StatusOK {
		t.Fatalf("PATCH = %d %v", result.status, result.body)
	}
	bmc := lab.machine().IPMI
	if bmc.BootDevice != vm.BootDeviceCDROM || bmc.BootPersistent || bmc.BootMode != vm.BootModeUEFI || bmc.BootTarget != "UsbCd" ||
		bmc.EffectiveBootDevice(vm.FirmwareUEFI) != vm.BootDeviceCDROM {
		t.Fatalf("stored override = %#v", bmc)
	}
	if enabled, target, mode := boot(lab.get("/redfish/v1/Systems/1")); enabled != "Once" || target != "UsbCd" || mode != "UEFI" {
		t.Fatalf("boot override = %s %s %s", enabled, target, mode)
	}

	// An IPMI request changes what Redfish reports.
	if err := lab.manager.SetIPMIBootFlags(lab.vmID, vm.BootDevicePXE, true, true); err != nil {
		t.Fatal(err)
	}
	if enabled, target, mode := boot(lab.get("/redfish/v1/Systems/1")); enabled != "Continuous" || target != "Pxe" || mode != "UEFI" {
		t.Fatalf("boot override after IPMI = %s %s %s", enabled, target, mode)
	}
	// Disabling keeps the mode, as the real BMC does.
	lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{"BootSourceOverrideEnabled": "Disabled"}}, true)
	if enabled, target, mode := boot(lab.get("/redfish/v1/Systems/1")); enabled != "Disabled" || target != "None" || mode != "UEFI" {
		t.Fatalf("disabled boot override = %s %s %s", enabled, target, mode)
	}
}

func TestCDBootOverrideInLegacyModeIsIgnored(t *testing.T) {
	lab := newLab(t, 1, secured())
	// The client forgets BootSourceOverrideMode, which defaults to Legacy.
	lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{
		"BootSourceOverrideEnabled": "Once", "BootSourceOverrideTarget": "Cd",
	}}, true)
	bmc := lab.machine().IPMI
	if enabled, target, mode := boot(lab.get("/redfish/v1/Systems/1")); enabled != "Once" || target != "Cd" || mode != "Legacy" {
		t.Fatalf("boot override = %s %s %s", enabled, target, mode)
	}
	if bmc.BootMode != vm.BootModeLegacy || bmc.EffectiveBootDevice(vm.FirmwareUEFI) != vm.BootDeviceNone {
		t.Fatalf("a Legacy CD override must not reach the UEFI firmware: %#v", bmc)
	}
	// The same override with UEFI takes effect.
	lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{"BootSourceOverrideMode": "UEFI"}}, true)
	if bmc = lab.machine().IPMI; bmc.EffectiveBootDevice(vm.FirmwareUEFI) != vm.BootDeviceCDROM {
		t.Fatalf("a UEFI CD override must take effect: %#v", bmc)
	}
}

func TestOnceBootOverrideClearsAfterTheNextBoot(t *testing.T) {
	lab := newLab(t, 1, secured())
	lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{
		"BootSourceOverrideEnabled": "Once", "BootSourceOverrideTarget": "UsbCd", "BootSourceOverrideMode": "UEFI",
	}}, true)
	if result := lab.do(http.MethodPost, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", map[string]any{"ResetType": "On"}, true); result.status != http.StatusOK {
		t.Fatalf("Reset On = %d %v", result.status, result.body)
	}
	system := lab.get("/redfish/v1/Systems/1")
	if enabled, target, mode := boot(system); system["PowerState"] != "On" || enabled != "Disabled" || target != "None" || mode != "UEFI" {
		t.Fatalf("after the boot: %s, override %s %s %s", system["PowerState"], enabled, target, mode)
	}
	// The running VM's firmware order was restored for later reboots.
	if orders := lab.hypervisor.BootOrders; len(orders) == 0 || orders[len(orders)-1] != vm.BootDeviceNone {
		t.Fatalf("boot order was not restored after the one-time boot: %v", orders)
	}
	// A continuous override survives.
	lab.do(http.MethodPatch, "/redfish/v1/Systems/1", map[string]any{"Boot": map[string]any{"BootSourceOverrideEnabled": "Continuous", "BootSourceOverrideTarget": "Pxe"}}, true)
	lab.do(http.MethodPost, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", map[string]any{"ResetType": "ForceRestart"}, true)
	if enabled, target, _ := boot(lab.get("/redfish/v1/Systems/1")); enabled != "Continuous" || target != "Pxe" {
		t.Fatalf("continuous override after a restart = %s %s", enabled, target)
	}
}

func TestPatchSystemRejectsBadInput(t *testing.T) {
	lab := newLab(t, 1, secured())
	for name, test := range map[string]struct {
		body      any
		status    int
		messageID string
	}{
		"unknown enabled":         {map[string]any{"Boot": map[string]any{"BootSourceOverrideEnabled": "Sometimes"}}, 400, "PropertyValueNotInList"},
		"unknown target":          {map[string]any{"Boot": map[string]any{"BootSourceOverrideTarget": "Tape"}}, 400, "PropertyValueNotInList"},
		"advertised UefiBootNext": {map[string]any{"Boot": map[string]any{"BootSourceOverrideTarget": "UefiBootNext"}}, 400, "PropertyValueError"},
		"unknown mode":            {map[string]any{"Boot": map[string]any{"BootSourceOverrideMode": "EFI"}}, 400, "PropertyValueNotInList"},
		"target as number":        {map[string]any{"Boot": map[string]any{"BootSourceOverrideTarget": 5}}, 400, "PropertyValueTypeError"},
		"boot as string":          {map[string]any{"Boot": "Cd"}, 400, "PropertyValueTypeError"},
		"unknown boot property":   {map[string]any{"Boot": map[string]any{"BootSource": "Cd"}}, 400, "PropertyUnknown"},
		"read-only property":      {map[string]any{"PowerState": "On"}, 400, "PropertyNotWritable"},
		"unknown property":        {map[string]any{"Frobnicate": true}, 400, "PropertyUnknown"},
		"empty object":            {map[string]any{}, 400, "EmptyJSON"},
		"malformed JSON":          {`{"Boot":`, 400, "MalformedJSON"},
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, lab.do(http.MethodPatch, "/redfish/v1/Systems/1", test.body, true), test.status, test.messageID)
		})
	}
	if bmc := lab.machine().IPMI; bmc.BootDevice != 0 || bmc.BootMode != "" {
		t.Fatalf("rejected PATCHes changed the override: %#v", bmc)
	}

	// A stale If-Match is refused; the current ETag is accepted.
	request, _ := http.NewRequest(http.MethodPatch, lab.server.URL+"/redfish/v1/Systems/1", strings.NewReader(`{"Boot":{"BootSourceOverrideTarget":"Pxe","BootSourceOverrideEnabled":"Once"}}`))
	request.SetBasicAuth(testUser, testPassword)
	request.Header.Set("If-Match", `"stale"`)
	result, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match = %d", result.StatusCode)
	}
	current := lab.do(http.MethodGet, "/redfish/v1/Systems/1", nil, true).header.Get("ETag")
	request, _ = http.NewRequest(http.MethodPatch, lab.server.URL+"/redfish/v1/Systems/1", strings.NewReader(`{"Boot":{"BootSourceOverrideTarget":"Pxe","BootSourceOverrideEnabled":"Once"}}`))
	request.SetBasicAuth(testUser, testPassword)
	request.Header.Set("If-Match", current)
	if result, err = http.DefaultClient.Do(request); err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != http.StatusOK || lab.machine().IPMI.BootDevice != vm.BootDevicePXE {
		t.Fatalf("current If-Match = %d", result.StatusCode)
	}
}

func TestResetMapsOntoPowerOperations(t *testing.T) {
	lab := newLab(t, 1, secured())
	reset := func(resetType string) response {
		return lab.do(http.MethodPost, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", map[string]any{"ResetType": resetType}, true)
	}
	powered := func() string { return lab.get("/redfish/v1/Systems/1")["PowerState"].(string) }

	expectError(t, reset("ForceRestart"), http.StatusConflict, "ResourceInUse")
	expectError(t, reset("Nmi"), http.StatusConflict, "ResourceInUse")
	if result := reset("ForceOff"); result.status != http.StatusOK || powered() != "Off" {
		t.Fatalf("ForceOff while off = %d", result.status)
	}
	if result := reset("On"); result.status != http.StatusOK || powered() != "On" {
		t.Fatalf("On = %d %v", result.status, result.body)
	}
	if result := reset("ForceOn"); result.status != http.StatusOK || powered() != "On" {
		t.Fatalf("ForceOn while on = %d", result.status)
	}
	if result := reset("ForceRestart"); result.status != http.StatusOK || !lab.hypervisor.ResetCalled {
		t.Fatalf("ForceRestart = %d", result.status)
	}
	if result := reset("Nmi"); result.status != http.StatusOK || lab.hypervisor.NMIs != 1 {
		t.Fatalf("Nmi = %d", result.status)
	}
	pid := lab.machine().PID
	if result := reset("PowerCycle"); result.status != http.StatusOK || !lab.hypervisor.ForcedStop || powered() != "On" || lab.machine().PID == pid {
		t.Fatalf("PowerCycle = %d %v", result.status, result.body)
	}
	if result := reset("GracefulShutdown"); result.status != http.StatusOK || !lab.hypervisor.GracefulStopped {
		t.Fatalf("GracefulShutdown = %d", result.status)
	}
	if result := reset("ForceOff"); result.status != http.StatusOK || powered() != "Off" {
		t.Fatalf("ForceOff = %d", result.status)
	}
	if result := reset("FullPowerCycle"); result.status != http.StatusOK || powered() != "On" {
		t.Fatalf("FullPowerCycle while off = %d", result.status)
	}

	expectError(t, lab.do(http.MethodPost, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", map[string]any{}, true), http.StatusBadRequest, "ActionParameterMissing")
	expectError(t, reset("PushPowerButton"), http.StatusBadRequest, "ActionParameterValueNotInList")
	expectError(t, lab.do(http.MethodPost, "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", map[string]any{"ResetType": "On", "Delay": 5}, true), http.StatusBadRequest, "ActionParameterUnknown")
}

func TestCertificateIsGeneratedOnceAndKeptPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "redfish-tls.pem")
	first, err := LoadOrCreateCertificate(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("certificate file mode = %v, %v", info.Mode(), err)
	}
	second, err := LoadOrCreateCertificate(path)
	if err != nil || !bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Fatalf("certificate was not reused: %v", err)
	}
}
