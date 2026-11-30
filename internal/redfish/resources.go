package redfish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/roflware/app-runner/internal/validate"
	"github.com/roflware/app-runner/internal/vm"
)

func link(path string) map[string]any {
	return map[string]any{"@odata.id": path}
}

func collection(odataType, path, name, description string, members ...string) map[string]any {
	links := make([]any, 0, len(members))
	for _, member := range members {
		links = append(links, link(member))
	}
	return map[string]any{
		"@odata.type": odataType, "@odata.id": path, "Name": name, "Description": description,
		"Members@odata.count": len(links), "Members": links,
	}
}

// identity derives stable, made-up hardware identifiers from the VM ID.
func identity(machine vm.VirtualMachine) (uuid, serial string) {
	sum := sha256.Sum256([]byte("app-runner/" + machine.ID))
	digits := strings.ToUpper(hex.EncodeToString(sum[:16]))
	uuid = digits[0:8] + "-" + digits[8:12] + "-" + digits[12:16] + "-" + digits[16:20] + "-" + digits[20:32]
	return uuid, "AR" + digits[:13]
}

func (s *Service) serviceRoot(machine vm.VirtualMachine) (map[string]any, error) {
	uuid, _ := identity(machine)
	return map[string]any{
		"@odata.type": "#ServiceRoot.v1_19_0.ServiceRoot", "@odata.id": "/redfish/v1", "Id": "ServiceRoot",
		"Name": "Root Service", "RedfishVersion": Version, "UUID": uuid, "Vendor": "Supermicro", "Product": nil,
		"Systems": link("/redfish/v1/Systems"), "Managers": link("/redfish/v1/Managers"),
		"Links": map[string]any{},
		"Oem":   map[string]any{},
	}, nil
}

func (s *Service) systems(vm.VirtualMachine) (map[string]any, error) {
	return collection("#ComputerSystemCollection.ComputerSystemCollection", "/redfish/v1/Systems",
		"Computer System Collection", "Computer System Collection", "/redfish/v1/Systems/1"), nil
}

func (s *Service) managers(vm.VirtualMachine) (map[string]any, error) {
	return collection("#ManagerCollection.ManagerCollection", "/redfish/v1/Managers",
		"Manager Collection", "Manager Collection", "/redfish/v1/Managers/1"), nil
}

func powerState(machine vm.VirtualMachine) string {
	if vm.IsActive(machine) {
		return "On"
	}
	return "Off"
}

// Boot override values. The targets are those the real BMC advertises;
// only supportedTargets can be set.
var (
	overrideEnabledValues = []string{"Once", "Continuous", "Disabled"}
	advertisedTargets     = []string{"None", "Pxe", "Floppy", "Cd", "Usb", "Hdd", "BiosSetup", "UsbCd", "Diags", "UefiBootNext"}
	supportedTargets      = map[string]uint8{
		"None": vm.BootDeviceNone, "Pxe": vm.BootDevicePXE, "Hdd": vm.BootDeviceDisk,
		"Cd": vm.BootDeviceCDROM, "UsbCd": vm.BootDeviceCDROM,
	}
	overrideModes = []string{string(vm.BootModeLegacy), string(vm.BootModeUEFI)}
	resetTypes    = []string{"On", "ForceOff", "GracefulShutdown", "GracefulRestart", "ForceRestart", "PowerCycle", "FullPowerCycle", "Nmi", "ForceOn"}
)

// bootOverride renders the shared IPMI/Redfish boot override the way the
// BMC reports it. The mode reads Legacy unless UEFI was chosen.
func bootOverride(bmc vm.IPMIConfig) (enabled, target, mode string) {
	mode = string(vm.BootModeLegacy)
	if bmc.BootMode == vm.BootModeUEFI {
		mode = string(vm.BootModeUEFI)
	}
	if bmc.BootDevice == vm.BootDeviceNone {
		return "Disabled", "None", mode
	}
	enabled = "Once"
	if bmc.BootPersistent {
		enabled = "Continuous"
	}
	if device, found := supportedTargets[bmc.BootTarget]; found && device == bmc.BootDevice {
		return enabled, bmc.BootTarget, mode
	}
	switch bmc.BootDevice {
	case vm.BootDevicePXE:
		target = "Pxe"
	case vm.BootDeviceDisk:
		target = "Hdd"
	case vm.BootDeviceCDROM:
		target = "Cd"
	default:
		target = "None"
	}
	return enabled, target, mode
}

func (s *Service) system(machine vm.VirtualMachine) (map[string]any, error) {
	uuid, serial := identity(machine)
	enabled, target, mode := bootOverride(machine.IPMI)
	bios := "SeaBIOS"
	if machine.Firmware == vm.FirmwareUEFI {
		bios = "OVMF"
	}
	return map[string]any{
		"@odata.type": "#ComputerSystem.v1_25_0.ComputerSystem", "@odata.id": "/redfish/v1/Systems/1",
		"Id": "1", "Name": "System", "Description": "App Runner virtual machine " + machine.Name,
		"Status":       map[string]any{"State": "Enabled", "Health": "OK", "HealthRollup": "OK"},
		"SerialNumber": serial, "PartNumber": "APP-RUNNER-VM", "AssetTag": nil, "SystemType": "Physical",
		"BiosVersion": bios, "Manufacturer": "Supermicro", "Model": "App Runner VM", "SKU": "To be filled by O.E.M.",
		"UUID":             uuid,
		"HostName":         machine.Name,
		"ProcessorSummary": map[string]any{"Count": 1, "LogicalProcessorCount": machine.CPUs, "Model": "QEMU host CPU"},
		"MemorySummary":    map[string]any{"TotalSystemMemoryGiB": float64(machine.MemoryMiB) / 1024},
		"PowerState":       powerState(machine),
		"Boot": map[string]any{
			"BootSourceOverrideEnabled":                        enabled,
			"BootSourceOverrideMode":                           mode,
			"BootSourceOverrideTarget":                         target,
			"BootSourceOverrideTarget@Redfish.AllowableValues": advertisedTargets,
		},
		"VirtualMedia": link("/redfish/v1/Managers/1/VirtualMedia"),
		"Links":        map[string]any{"ManagedBy": []any{link("/redfish/v1/Managers/1")}},
		"Actions": map[string]any{
			"#ComputerSystem.Reset": map[string]any{
				"target":                            "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
				"@Redfish.ActionInfo":               "/redfish/v1/Systems/1/ResetActionInfo",
				"ResetType@Redfish.AllowableValues": resetTypes,
			},
		},
	}, nil
}

func (s *Service) resetActionInfo(vm.VirtualMachine) (map[string]any, error) {
	return map[string]any{
		"@odata.type": "#ActionInfo.v1_4_2.ActionInfo", "@odata.id": "/redfish/v1/Systems/1/ResetActionInfo",
		"Id": "ResetActionInfo", "Name": "Reset Action Info",
		"Parameters": []any{map[string]any{"Name": "ResetType", "Required": true, "DataType": "String", "AllowableValues": resetTypes}},
	}, nil
}

// patchSystem changes the boot override; Boot's three override properties
// are the only writable ones. Unset properties keep their values.
func (s *Service) patchSystem(request *http.Request, machine vm.VirtualMachine) error {
	body, err := decodeBody(request)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return badRequest(message{
			ID: "Base.1.18.EmptyJSON", Text: "The request body submitted contained an empty JSON object and the service is unable to process it.",
			Resolution: "Add properties in the JSON object and resubmit the request.",
		})
	}
	for name := range body {
		if name == "Boot" || strings.HasPrefix(name, "@") {
			continue
		}
		if readOnlySystemProperty(name) {
			return propertyNotWritable(name)
		}
		return propertyUnknown(name)
	}
	var boot map[string]json.RawMessage
	if err := json.Unmarshal(body["Boot"], &boot); err != nil || boot == nil {
		return badRequest(message{
			ID: "Base.1.18.PropertyValueTypeError", Args: []any{string(body["Boot"]), "Boot"},
			Text:       fmt.Sprintf("The value '%s' for the property Boot is of a different type than the property can accept.", body["Boot"]),
			Resolution: "Correct the value for the property in the request body and resubmit the request if the operation failed.",
		})
	}
	enabled, target, mode := bootOverride(machine.IPMI)
	for name, raw := range boot {
		var value string
		switch name {
		case "BootSourceOverrideEnabled", "BootSourceOverrideTarget", "BootSourceOverrideMode":
			if err := json.Unmarshal(raw, &value); err != nil {
				return badRequest(message{
					ID: "Base.1.18.PropertyValueTypeError", Args: []any{string(raw), "Boot/" + name},
					Text:       fmt.Sprintf("The value '%s' for the property Boot/%s is of a different type than the property can accept.", raw, name),
					Resolution: "Correct the value for the property in the request body and resubmit the request if the operation failed.",
				})
			}
		case "BootNext", "BootOrder", "AutomaticRetryConfig", "UefiTargetBootSourceOverride", "HttpBootUri":
			return propertyNotWritable("Boot/" + name)
		default:
			return propertyUnknown("Boot/" + name)
		}
		switch name {
		case "BootSourceOverrideEnabled":
			if !slices.Contains(overrideEnabledValues, value) {
				return propertyValueNotInList(value, "Boot/BootSourceOverrideEnabled")
			}
			enabled = value
		case "BootSourceOverrideTarget":
			if !slices.Contains(advertisedTargets, value) {
				return propertyValueNotInList(value, "Boot/BootSourceOverrideTarget")
			}
			if _, supported := supportedTargets[value]; !supported {
				return badRequest(message{
					ID: "Base.1.18.PropertyValueError", Args: []any{"Boot/BootSourceOverrideTarget"},
					Text:       fmt.Sprintf("The value '%s' for the property Boot/BootSourceOverrideTarget is advertised but not supported by the App Runner lab BMC.", value),
					Resolution: "Use None, Pxe, Cd, UsbCd, or Hdd.",
				})
			}
			target = value
		case "BootSourceOverrideMode":
			if !slices.Contains(overrideModes, value) {
				return propertyValueNotInList(value, "Boot/BootSourceOverrideMode")
			}
			mode = value
		}
	}
	override := vm.BootOverride{Mode: vm.BootMode(mode)}
	if enabled != "Disabled" && target != "None" {
		override.Device = supportedTargets[target]
		override.Persistent = enabled == "Continuous"
		override.Target = target
	}
	return s.vmError(s.machines.SetBootOverride(s.vmID, override))
}

// readOnlySystemProperty reports whether name is a ComputerSystem property
// that cannot be patched here.
func readOnlySystemProperty(name string) bool {
	switch name {
	case "Id", "Name", "Description", "Status", "SerialNumber", "PartNumber", "AssetTag", "SystemType", "BiosVersion",
		"Manufacturer", "Model", "SKU", "UUID", "HostName", "ProcessorSummary", "MemorySummary", "PowerState",
		"VirtualMedia", "Links", "Actions", "IndicatorLED", "LocationIndicatorActive":
		return true
	}
	return false
}

const resetAction = "ComputerSystem.Reset"

// reset maps ComputerSystem.Reset onto VM power operations. Powering on a
// running system or off a stopped one succeeds without change; restarting
// or interrupting a stopped one conflicts with its power state.
func (s *Service) reset(request *http.Request, machine vm.VirtualMachine) error {
	body, err := decodeBody(request)
	if err != nil {
		return err
	}
	if err := rejectUnknownParameters(body, resetAction, "ResetType"); err != nil {
		return err
	}
	resetType, found, err := stringParameter(body, "ResetType", resetAction)
	if err != nil {
		return err
	}
	if !found {
		return badRequest(message{
			ID: "Base.1.18.ActionParameterMissing", Args: []any{resetAction, "ResetType"},
			Text:       "The action ComputerSystem.Reset requires the parameter ResetType to be present in the request body.",
			Resolution: "Supply the action with the required parameter in the request body when the request is resubmitted.",
		})
	}
	if !slices.Contains(resetTypes, resetType) {
		return parameterValueNotInList(resetType, "ResetType", resetAction)
	}
	on := vm.IsActive(machine)
	switch resetType {
	case "On", "ForceOn":
		if on {
			return nil
		}
		_, err = s.machines.Start(s.vmID)
	case "ForceOff":
		if !on {
			return nil
		}
		_, err = s.machines.Stop(s.vmID, true, 0)
	case "GracefulShutdown":
		if !on {
			return nil
		}
		_, err = s.machines.Stop(s.vmID, false, 0)
	case "GracefulRestart", "ForceRestart":
		if !on {
			return conflict("The system is powered off; use On or PowerCycle to power it on.")
		}
		_, err = s.machines.Reboot(s.vmID)
	case "PowerCycle", "FullPowerCycle":
		if on {
			if _, err = s.machines.Stop(s.vmID, true, 0); err != nil {
				return s.vmError(err)
			}
		}
		_, err = s.machines.Start(s.vmID)
	case "Nmi":
		err = s.machines.InjectNMI(s.vmID)
	}
	return s.vmError(err)
}

// vmError maps VM manager errors onto Redfish responses.
func (s *Service) vmError(err error) error {
	var field *validate.FieldError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vm.ErrNotRunning), errors.Is(err, vm.ErrAlreadyRunning), errors.Is(err, vm.ErrBusy):
		return conflict(err.Error())
	case errors.Is(err, vm.ErrMediaUnavailable), errors.As(err, &field):
		return badRequest(messageGeneralError(err.Error()))
	default:
		return err
	}
}

func (s *Service) manager(machine vm.VirtualMachine) (map[string]any, error) {
	uuid, _ := identity(machine)
	return map[string]any{
		"@odata.type": "#Manager.v1_22_0.Manager", "@odata.id": "/redfish/v1/Managers/1", "Id": "1", "Name": "Manager",
		"Description": "BMC", "ManagerType": "BMC", "UUID": uuid, "Model": "App Runner virtual BMC",
		"FirmwareVersion": FirmwareVersion, "DateTime": s.now().UTC().Format("2006-01-02T15:04:05Z"),
		"Status":         map[string]any{"State": "Enabled", "Health": "OK"},
		"VirtualMedia":   link("/redfish/v1/Managers/1/VirtualMedia"),
		"HostInterfaces": link("/redfish/v1/Managers/1/HostInterfaces"),
		"Links":          map[string]any{"ManagerForServers": []any{link("/redfish/v1/Systems/1")}},
		"Actions":        map[string]any{},
		"Oem": map[string]any{"Supermicro": map[string]any{
			"@odata.type":  "#SmcManagerExtensions.v1_0_0.Manager",
			"KCSInterface": link("/redfish/v1/Managers/1/Oem/Supermicro/KCSInterface"),
		}},
	}, nil
}

func virtualMediaPath(slot int) string {
	return fmt.Sprintf("/redfish/v1/Managers/1/VirtualMedia/VirtualMedia%d", slot)
}

func (s *Service) virtualMediaCollection(vm.VirtualMachine) (map[string]any, error) {
	members := make([]string, 0, VirtualMediaSlots)
	for slot := 1; slot <= VirtualMediaSlots; slot++ {
		members = append(members, virtualMediaPath(slot))
	}
	return collection("#VirtualMediaCollection.VirtualMediaCollection", "/redfish/v1/Managers/1/VirtualMedia",
		"Virtual Media Collection", "Collection of Virtual Media for this System", members...), nil
}

// slotDrive returns the VM CD-ROM behind a virtual media slot: slot N is
// the VM's Nth CD-ROM drive.
func slotDrive(machine vm.VirtualMachine, slot int) (vm.CDROM, bool) {
	if slot < 1 || slot > len(machine.CDROMs) {
		return vm.CDROM{}, false
	}
	return machine.CDROMs[slot-1], true
}

func transferProtocol(image string) string {
	if strings.HasPrefix(strings.ToLower(image), "https:") {
		return "HTTPS"
	}
	return "HTTP"
}

func imageName(image string) string {
	trimmed := image
	if index := strings.IndexAny(trimmed, "?#"); index >= 0 {
		trimmed = trimmed[:index]
	}
	return path.Base(trimmed)
}

// virtualMedia renders a slot. Like the real BMC, a slot keeps showing its
// last streamed Image after an eject, with Inserted false.
func (s *Service) virtualMedia(machine vm.VirtualMachine, slot int) map[string]any {
	base := virtualMediaPath(slot)
	body := map[string]any{
		"@odata.type": "#VirtualMedia.v1_6_4.VirtualMedia", "@odata.id": base, "Id": fmt.Sprintf("VirtualMedia%d", slot),
		"Name": "Virtual Removable Media", "MediaTypes": []string{"CD", "DVD", "Floppy", "USBStick"},
		"Inserted": false, "Image": nil, "TransferMethod": nil, "ImageName": nil, "ConnectedVia": "NotConnected",
		"UserName": nil, "Password": nil, "WriteProtected": nil, "TransferProtocolType": nil, "VerifyCertificate": nil,
		"Oem": map[string]any{"Supermicro": map[string]any{"AcceptSelfSigned": nil, "@odata.type": "#VirtualMediaConfig.v1_0_0.VirtualMediaConfig"}},
		"Actions": map[string]any{
			"Oem": map[string]any{},
			"#VirtualMedia.InsertMedia": map[string]any{
				"target": base + "/Actions/VirtualMedia.InsertMedia", "@Redfish.ActionInfo": base + "/InsertMediaActionInfo",
			},
			"#VirtualMedia.EjectMedia": map[string]any{"target": base + "/Actions/VirtualMedia.EjectMedia"},
		},
	}
	drive, found := slotDrive(machine, slot)
	if !found {
		return body
	}
	switch {
	case drive.ISOName != "":
		body["Inserted"], body["Image"], body["ImageName"], body["ConnectedVia"] = true, drive.ISOName, imageName(drive.ISOName), "URI"
		body["WriteProtected"] = true
		return body
	case drive.URL != "":
		body["Inserted"], body["ConnectedVia"] = true, "URI"
		fallthrough
	case drive.LastURL != "":
		image := drive.URL
		if image == "" {
			image = drive.LastURL
		}
		body["Image"], body["ImageName"], body["TransferMethod"] = image, imageName(image), "Stream"
		body["TransferProtocolType"], body["WriteProtected"], body["VerifyCertificate"] = transferProtocol(image), true, false
		body["Oem"].(map[string]any)["Supermicro"].(map[string]any)["AcceptSelfSigned"] = false
	}
	return body
}

func insertMediaActionInfo(slot int) map[string]any {
	parameter := func(name string, required bool, dataType string) map[string]any {
		return map[string]any{"Name": name, "Required": required, "DataType": dataType}
	}
	return map[string]any{
		"@odata.type": "#ActionInfo.v1_4_2.ActionInfo", "@odata.id": virtualMediaPath(slot) + "/InsertMediaActionInfo",
		"Id": "InsertMediaActionInfo", "Name": "Insert Media Action Info",
		"Parameters": []any{
			parameter("Image", true, "String"), parameter("UserName", false, "String"), parameter("Password", false, "String"),
			parameter("Inserted", false, "Boolean"), parameter("TransferMethod", false, "String"),
			parameter("TransferProtocolType", false, "String"), parameter("WriteProtected", false, "Boolean"),
		},
	}
}

const insertAction = "VirtualMedia.InsertMedia"

// insertMedia streams an HTTP(S) image into the slot's CD-ROM drive. A slot
// that already holds media must be ejected first.
func (s *Service) insertMedia(request *http.Request, machine vm.VirtualMachine, slot int) error {
	body, err := decodeBody(request)
	if err != nil {
		return err
	}
	if err := rejectUnknownParameters(body, insertAction, "Image", "TransferProtocolType", "TransferMethod", "Inserted",
		"WriteProtected", "UserName", "Password"); err != nil {
		return err
	}
	image, found, err := stringParameter(body, "Image", insertAction)
	if err != nil {
		return err
	}
	if !found || image == "" {
		return badRequest(message{
			ID: "Base.1.18.ActionParameterMissing", Args: []any{insertAction, "Image"},
			Text:       "The action VirtualMedia.InsertMedia requires the parameter Image to be present in the request body.",
			Resolution: "Supply the action with the required parameter in the request body when the request is resubmitted.",
		})
	}
	if err := validate.MediaURL(image); err != nil {
		return parameterValueError("Image", insertAction, err.Error())
	}
	if protocol, found, err := stringParameter(body, "TransferProtocolType", insertAction); err != nil {
		return err
	} else if found {
		if protocol != "HTTP" && protocol != "HTTPS" {
			return parameterValueNotInList(protocol, "TransferProtocolType", insertAction)
		}
		if protocol != transferProtocol(image) {
			return parameterValueError("TransferProtocolType", insertAction, fmt.Sprintf("%s does not match the scheme of the Image URL", protocol))
		}
	}
	if method, found, err := stringParameter(body, "TransferMethod", insertAction); err != nil {
		return err
	} else if found && method != "Stream" {
		return parameterValueNotInList(method, "TransferMethod", insertAction)
	}
	for _, name := range []string{"Inserted", "WriteProtected"} {
		value, found, err := boolParameter(body, name, insertAction)
		if err != nil {
			return err
		}
		if found && !value {
			return parameterValueNotInList(value, name, insertAction)
		}
	}
	for _, name := range []string{"UserName", "Password"} {
		if value, _, err := stringParameter(body, name, insertAction); err != nil {
			return err
		} else if value != "" {
			return parameterValueError(name, insertAction, "the App Runner lab BMC streams only images that need no credentials")
		}
	}
	drive, found := slotDrive(machine, slot)
	if !found {
		return badRequest(message{
			ID: "Base.1.18.ActionNotSupported", Args: []any{insertAction},
			Text: fmt.Sprintf("The action %s is not supported by VirtualMedia%d: the virtual machine has %d CD-ROM drive(s), and slot N uses the Nth drive.",
				insertAction, slot, len(machine.CDROMs)),
			Resolution: "Add CD-ROM drives to the virtual machine in App Runner, or use VirtualMedia1.",
		})
	}
	if drive.HasMedia() {
		return conflict(fmt.Sprintf("VirtualMedia%d already has media inserted; eject it first.", slot))
	}
	_, err = s.machines.UpdateCDROM(s.vmID, drive.ID, vm.CDROMSpec{URL: image})
	return s.vmError(err)
}

const ejectAction = "VirtualMedia.EjectMedia"

// ejectMedia empties the slot's drive; ejecting an empty slot succeeds.
func (s *Service) ejectMedia(request *http.Request, machine vm.VirtualMachine, slot int) error {
	body, err := decodeBody(request)
	if err != nil {
		return err
	}
	if err := rejectUnknownParameters(body, ejectAction); err != nil {
		return err
	}
	drive, found := slotDrive(machine, slot)
	if !found || !drive.HasMedia() {
		return nil
	}
	_, err = s.machines.UpdateCDROM(s.vmID, drive.ID, vm.CDROMSpec{})
	return s.vmError(err)
}

func (s *Service) hostInterfaces(vm.VirtualMachine) (map[string]any, error) {
	return collection("#HostInterfaceCollection.HostInterfaceCollection", "/redfish/v1/Managers/1/HostInterfaces",
		"Host Interface Collection", "Collection of HostInterfaces for this Manager", "/redfish/v1/Managers/1/HostInterfaces/1"), nil
}

// hostInterface reports the configured Redfish host interface, through
// which a host OS could reach the BMC, read-only.
func (s *Service) hostInterface(vm.VirtualMachine) (map[string]any, error) {
	settings := s.settings.HostInterface
	state := "Disabled"
	if settings.InterfaceEnabled {
		state = "Enabled"
	}
	bootstrapping := settings.CredentialBootstrapping
	return map[string]any{
		"@odata.type": "#HostInterface.v1_3_2.HostInterface", "@odata.id": "/redfish/v1/Managers/1/HostInterfaces/1",
		"Id": "1", "Name": "Host Interface", "Description": "Management Host Interface",
		"HostInterfaceType": "NetworkHostInterface", "Status": map[string]any{"State": state, "Health": "OK"},
		"InterfaceEnabled": settings.InterfaceEnabled, "ExternallyAccessible": false,
		"AuthenticationModes": []string{"BasicAuth", "RedfishSessionAuth"},
		"CredentialBootstrapping": map[string]any{
			"Enabled": bootstrapping.Enabled, "EnableAfterReset": bootstrapping.EnableAfterReset, "RoleId": bootstrapping.RoleID,
		},
		"Links": map[string]any{
			"ComputerSystems":             []any{link("/redfish/v1/Systems/1")},
			"CredentialBootstrappingRole": link("/redfish/v1/AccountService/Roles/" + bootstrapping.RoleID),
		},
		"Oem": map[string]any{},
	}, nil
}

// kcsInterface reports the configured in-band IPMI (KCS) privilege.
func (s *Service) kcsInterface(vm.VirtualMachine) (map[string]any, error) {
	return map[string]any{
		"@odata.type": "#KCSInterface.v1_1_0.KCSInterface", "@odata.id": "/redfish/v1/Managers/1/Oem/Supermicro/KCSInterface",
		"Id": "KCS Interface", "Name": "KCS Interface", "Privilege": s.settings.KCSPrivilege,
	}, nil
}
