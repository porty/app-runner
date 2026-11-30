// Package redfish serves the Redfish subset of a Supermicro BMC (firmware
// 01.07.08.01, Redfish 1.22.2) for one VM, so a bare-metal provisioning
// client can drive a VM through the same paths, actions, and quirks it
// meets on the hardware: virtual media streamed from HTTP(S), a boot
// override shared with the VM's IPMI interface, and ComputerSystem.Reset.
// The ipmi package serves it over HTTPS on the BMC's address.
package redfish

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/roflware/app-runner/internal/config"
	"github.com/roflware/app-runner/internal/vm"
)

// Machines is the VM manager surface the Redfish service drives.
type Machines interface {
	Get(id string) (vm.VirtualMachine, error)
	Start(id string) (vm.VirtualMachine, error)
	Stop(id string, force bool, timeout time.Duration) (vm.VirtualMachine, error)
	Reboot(id string) (vm.VirtualMachine, error)
	InjectNMI(id string) error
	UpdateCDROM(id, cdromID string, spec vm.CDROMSpec) (vm.VirtualMachine, error)
	SetBootOverride(id string, override vm.BootOverride) error
}

const (
	// Version is the Redfish protocol version the real BMC reports.
	Version = "1.22.2"
	// FirmwareVersion is the BMC firmware whose behaviour is imitated.
	FirmwareVersion = "01.07.08.01"
	// VirtualMediaSlots is the number of virtual media slots the BMC has.
	VirtualMediaSlots = 3
)

// Service is the Redfish service of one VM's virtual BMC. It reads the VM's
// BMC credentials on every request, so rotated credentials apply at once.
type Service struct {
	machines Machines
	vmID     string
	settings config.Redfish
	now      func() time.Time
	routes   []route
}

func NewService(machines Machines, vmID string, settings config.Redfish) *Service {
	service := &Service{machines: machines, vmID: vmID, settings: settings, now: time.Now}
	service.routes = service.buildRoutes()
	return service
}

// route serves one resource. get renders it; post and patch, when set,
// handle those methods.
type route struct {
	path  string
	get   func(vm.VirtualMachine) (map[string]any, error)
	post  func(*http.Request, vm.VirtualMachine) error
	patch func(*http.Request, vm.VirtualMachine) error
	// public resources may be read without credentials, as the Redfish
	// specification requires of the service root.
	public bool
}

func (s *Service) buildRoutes() []route {
	routes := []route{
		{path: "/redfish", get: func(vm.VirtualMachine) (map[string]any, error) {
			return map[string]any{"v1": "/redfish/v1/"}, nil
		}, public: true},
		{path: "/redfish/v1", get: s.serviceRoot, public: true},
		{path: "/redfish/v1/Systems", get: s.systems},
		{path: "/redfish/v1/Systems/1", get: s.system, patch: s.patchSystem},
		{path: "/redfish/v1/Systems/1/ResetActionInfo", get: s.resetActionInfo},
		{path: "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", post: s.reset},
		{path: "/redfish/v1/Managers", get: s.managers},
		{path: "/redfish/v1/Managers/1", get: s.manager},
		{path: "/redfish/v1/Managers/1/VirtualMedia", get: s.virtualMediaCollection},
		{path: "/redfish/v1/Managers/1/HostInterfaces", get: s.hostInterfaces},
		{path: "/redfish/v1/Managers/1/HostInterfaces/1", get: s.hostInterface},
		{path: "/redfish/v1/Managers/1/Oem/Supermicro/KCSInterface", get: s.kcsInterface},
	}
	for slot := 1; slot <= VirtualMediaSlots; slot++ {
		slot := slot
		base := virtualMediaPath(slot)
		routes = append(routes,
			route{path: base, get: func(machine vm.VirtualMachine) (map[string]any, error) { return s.virtualMedia(machine, slot), nil }},
			route{path: base + "/InsertMediaActionInfo", get: func(vm.VirtualMachine) (map[string]any, error) { return insertMediaActionInfo(slot), nil }},
			route{path: base + "/Actions/VirtualMedia.InsertMedia", post: func(request *http.Request, machine vm.VirtualMachine) error {
				return s.insertMedia(request, machine, slot)
			}},
			route{path: base + "/Actions/VirtualMedia.EjectMedia", post: func(request *http.Request, machine vm.VirtualMachine) error {
				return s.ejectMedia(request, machine, slot)
			}},
		)
	}
	return routes
}

func (s *Service) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("OData-Version", "4.0")
	path := strings.TrimRight(request.URL.Path, "/")
	var matched *route
	for index := range s.routes {
		if strings.EqualFold(s.routes[index].path, path) {
			matched = &s.routes[index]
			break
		}
	}
	machine, err := s.machines.Get(s.vmID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, messageGeneralError("The virtual machine behind this BMC is unavailable: "+err.Error()))
		return
	}
	if (matched == nil || !matched.public) && !authorized(request, machine.IPMI) {
		response.Header().Set("WWW-Authenticate", `Basic realm="Redfish"`)
		writeError(response, http.StatusUnauthorized, message{
			ID: "Base.1.18.NoValidSession", Text: "There is no valid session established with the implementation.",
			Resolution: "Establish a session before attempting any operations.",
		})
		return
	}
	if matched == nil {
		writeError(response, http.StatusNotFound, message{
			ID: "Base.1.18.ResourceNotFound", Text: fmt.Sprintf("The requested resource of type Resource named '%s' was not found.", request.URL.Path),
			Args: []any{"Resource", request.URL.Path}, Resolution: "Provide a valid resource identifier and resubmit the request.",
		})
		return
	}
	allowed := matched.methods()
	switch {
	case (request.Method == http.MethodGet || request.Method == http.MethodHead) && matched.get != nil:
		s.serveGet(response, request, *matched, machine)
	case request.Method == http.MethodPost && matched.post != nil:
		s.serveAction(response, request, matched.post, machine)
	case request.Method == http.MethodPatch && matched.patch != nil:
		if !s.preconditionMet(response, request, *matched, machine) {
			return
		}
		s.serveAction(response, request, matched.patch, machine)
	default:
		response.Header().Set("Allow", strings.Join(allowed, ", "))
		writeError(response, http.StatusMethodNotAllowed, message{
			ID: "Base.1.18.OperationNotAllowed", Text: "The HTTP method is not allowed on this resource.",
			Resolution: "None.",
		})
	}
}

func (r route) methods() []string {
	var methods []string
	if r.get != nil {
		methods = append(methods, http.MethodGet, http.MethodHead)
	}
	if r.patch != nil {
		methods = append(methods, http.MethodPatch)
	}
	if r.post != nil {
		methods = append(methods, http.MethodPost)
	}
	return methods
}

// authorized checks HTTP Basic credentials against the BMC's user, the
// same one IPMI authenticates.
func authorized(request *http.Request, bmc vm.IPMIConfig) bool {
	username, password, ok := request.BasicAuth()
	if !ok || bmc.Username == "" {
		return false
	}
	userMatches := subtle.ConstantTimeCompare([]byte(username), []byte(bmc.Username))
	passwordMatches := subtle.ConstantTimeCompare([]byte(password), []byte(bmc.Password))
	return userMatches&passwordMatches == 1
}

func (s *Service) serveGet(response http.ResponseWriter, request *http.Request, matched route, machine vm.VirtualMachine) {
	body, err := matched.get(machine)
	if err != nil {
		writeError(response, http.StatusInternalServerError, messageGeneralError(err.Error()))
		return
	}
	if _, collection := body["Members"]; !collection && matched.path != "/redfish" {
		tag := etag(body)
		body["@odata.etag"] = tag
		response.Header().Set("ETag", tag)
	}
	writeJSON(response, http.StatusOK, body)
}

// preconditionMet honours If-Match on PATCH. The header is optional, as
// clients rarely send it; a stale one is refused.
func (s *Service) preconditionMet(response http.ResponseWriter, request *http.Request, matched route, machine vm.VirtualMachine) bool {
	ifMatch := strings.TrimSpace(request.Header.Get("If-Match"))
	if ifMatch == "" || ifMatch == "*" || matched.get == nil {
		return true
	}
	body, err := matched.get(machine)
	if err != nil {
		writeError(response, http.StatusInternalServerError, messageGeneralError(err.Error()))
		return false
	}
	current := etag(body)
	for _, candidate := range strings.Split(ifMatch, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == current {
			return true
		}
	}
	writeError(response, http.StatusPreconditionFailed, message{
		ID: "Base.1.18.PreconditionFailed", Text: "The ETag supplied did not match the ETag required to change this resource.",
		Resolution: "Try the operation again using the appropriate ETag.",
	})
	return false
}

func (s *Service) serveAction(response http.ResponseWriter, request *http.Request, handler func(*http.Request, vm.VirtualMachine) error, machine vm.VirtualMachine) {
	request.Body = http.MaxBytesReader(response, request.Body, 64<<10)
	if err := handler(request, machine); err != nil {
		var failure *actionError
		if !errors.As(err, &failure) {
			slog.Warn("Redfish operation failed", "vm", machine.Name, "path", request.URL.Path, "error", err)
			failure = &actionError{status: http.StatusInternalServerError, message: messageGeneralError(err.Error())}
		}
		writeError(response, failure.status, failure.message)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"@Message.ExtendedInfo": []any{message{
		ID: "Base.1.18.Success", Text: "The request completed successfully.", Severity: "OK", Resolution: "None",
	}.extendedInfo()}})
}

// etag is a strong entity tag over a resource's representation.
func etag(body map[string]any) string {
	delete(body, "@odata.etag")
	encoded, _ := json.Marshal(body)
	sum := sha256.Sum256(encoded)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func writeJSON(response http.ResponseWriter, status int, body any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-cache")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(body)
}

// message is a Redfish message registry entry.
type message struct {
	ID         string
	Text       string
	Args       []any
	Severity   string
	Resolution string
}

func (m message) extendedInfo() map[string]any {
	severity := m.Severity
	if severity == "" {
		severity = "Warning"
	}
	args := m.Args
	if args == nil {
		args = []any{}
	}
	return map[string]any{
		"@odata.type": "#Message.v1_1_1.Message", "MessageId": m.ID, "Message": m.Text, "MessageArgs": args,
		"Severity": severity, "MessageSeverity": severity, "Resolution": m.Resolution,
	}
}

func messageGeneralError(detail string) message {
	return message{
		ID: "Base.1.18.GeneralError", Text: "A general error has occurred. " + detail, Severity: "Critical",
		Resolution: "None.",
	}
}

// writeError sends a Redfish error response.
func writeError(response http.ResponseWriter, status int, detail message) {
	writeJSON(response, status, map[string]any{"error": map[string]any{
		"code": detail.ID, "message": detail.Text, "@Message.ExtendedInfo": []any{detail.extendedInfo()},
	}})
}

// actionError is a failed action or PATCH with its HTTP status.
type actionError struct {
	status  int
	message message
}

func (e *actionError) Error() string { return e.message.Text }

func badRequest(detail message) error {
	return &actionError{status: http.StatusBadRequest, message: detail}
}

func conflict(text string) error {
	return &actionError{status: http.StatusConflict, message: message{
		ID: "Base.1.18.ResourceInUse", Text: text, Resolution: "Remove the condition and resubmit the request if the operation failed.",
	}}
}

func parameterValueNotInList(value any, parameter, action string) error {
	return badRequest(message{
		ID: "Base.1.18.ActionParameterValueNotInList", Args: []any{fmt.Sprint(value), parameter, action},
		Text:       fmt.Sprintf("The value '%v' for the parameter %s in the action %s is not in the list of acceptable values.", value, parameter, action),
		Resolution: "Choose a value from the enumeration list that the implementation can support and resubmit the request if the operation failed.",
	})
}

func parameterValueError(parameter, action, detail string) error {
	return badRequest(message{
		ID: "Base.1.18.ActionParameterValueError", Args: []any{parameter, action},
		Text:       fmt.Sprintf("The value for the parameter %s in the action %s is invalid: %s", parameter, action, detail),
		Resolution: "Correct the value for the parameter in the request body and resubmit the request if the operation failed.",
	})
}

func parameterTypeError(value any, parameter, action string) error {
	return badRequest(message{
		ID: "Base.1.18.ActionParameterValueTypeError", Args: []any{fmt.Sprint(value), parameter, action},
		Text:       fmt.Sprintf("The value '%v' for the parameter %s in the action %s is of a different type than the parameter can accept.", value, parameter, action),
		Resolution: "Correct the value for the parameter in the request body and resubmit the request if the operation failed.",
	})
}

func propertyValueNotInList(value any, property string) error {
	return badRequest(message{
		ID: "Base.1.18.PropertyValueNotInList", Args: []any{fmt.Sprint(value), property},
		Text:       fmt.Sprintf("The value '%v' for the property %s is not in the list of acceptable values.", value, property),
		Resolution: "Choose a value from the enumeration list that the implementation can support and resubmit the request if the operation failed.",
	})
}

func propertyUnknown(property string) error {
	return badRequest(message{
		ID: "Base.1.18.PropertyUnknown", Args: []any{property},
		Text:       fmt.Sprintf("The property %s is not in the list of valid properties for the resource.", property),
		Resolution: "Remove the unknown property from the request body and resubmit the request if the operation failed.",
	})
}

func propertyNotWritable(property string) error {
	return badRequest(message{
		ID: "Base.1.18.PropertyNotWritable", Args: []any{property},
		Text:       fmt.Sprintf("The property %s is a read only property and cannot be assigned a value.", property),
		Resolution: "Remove the property from the request body and resubmit the request if the operation failed.",
	})
}

// decodeBody reads a JSON object request body. An empty body is an empty
// object, as action parameters are optional for some actions.
func decodeBody(request *http.Request) (map[string]json.RawMessage, error) {
	body := map[string]json.RawMessage{}
	decoder := json.NewDecoder(request.Body)
	if err := decoder.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return body, nil
		}
		return nil, badRequest(message{
			ID: "Base.1.18.MalformedJSON", Text: "The request body submitted was malformed JSON and could not be parsed by the receiving service.",
			Resolution: "Ensure that the request body is valid JSON and resubmit the request.",
		})
	}
	return body, nil
}

// stringParameter reads an optional string action parameter; JSON null is
// treated as absent.
func stringParameter(body map[string]json.RawMessage, name, action string) (string, bool, error) {
	raw, found := body[name]
	if !found || string(raw) == "null" {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false, parameterTypeError(string(raw), name, action)
	}
	return value, true, nil
}

func boolParameter(body map[string]json.RawMessage, name, action string) (bool, bool, error) {
	raw, found := body[name]
	if !found || string(raw) == "null" {
		return false, false, nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false, parameterTypeError(string(raw), name, action)
	}
	return value, true, nil
}

func rejectUnknownParameters(body map[string]json.RawMessage, action string, known ...string) error {
	for name := range body {
		found := false
		for _, candidate := range known {
			if name == candidate {
				found = true
				break
			}
		}
		if !found {
			return badRequest(message{
				ID: "Base.1.18.ActionParameterUnknown", Args: []any{action, name},
				Text:       fmt.Sprintf("The action %s was submitted with the invalid parameter %s.", action, name),
				Resolution: "Correct the invalid parameter and resubmit the request if the operation failed.",
			})
		}
	}
	return nil
}
