package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apprunnerv1 "github.com/roflware/app-runner/internal/gen/apprunner/v1"
)

func vmListServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/twirp/apprunner.v1.AppRunnerService/ListVMs" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if request.Method != http.MethodPost {
			t.Errorf("method = %q", request.Method)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"virtual_machines":[{"id":"vm-1","name":"example"}]}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestVMListUsesJSONTwirpAPI(t *testing.T) {
	server := vmListServer(t)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "json", "vm", "list"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "[{\"id\":\"vm-1\",\"name\":\"example\"}]\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestVMListDefaultsToTable(t *testing.T) {
	server := vmListServer(t)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "vm", "list"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "ID    NAME\nvm-1  example\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestVMListYAML(t *testing.T) {
	server := vmListServer(t)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "yaml", "vm", "list"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "- id: vm-1\n  name: example\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestUnknownOutputFormat(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"-o", "xml", "vm", "list"}, &output); err == nil {
		t.Fatal("expected an error for -o xml")
	}
}

// twirpServer serves canned JSON responses keyed by Twirp method name.
func twirpServer(t *testing.T, responses map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		method := request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]
		body, ok := responses[method]
		if !ok {
			t.Errorf("unexpected method %q", method)
			http.Error(response, `{"code":"unimplemented","msg":"unexpected"}`, http.StatusNotFound)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

const vmListJSON = `{"virtual_machines":[{"id":"vm-1","name":"example","nics":[{"id":"n0","mode":"NETWORK_MODE_BRIDGE","bridge_name":"br0","mac_address":"52:54:00:00:00:01"}]},{"id":"vm-2","name":"nat-vm","nics":[{"id":"n0","mode":"NETWORK_MODE_NAT","mac_address":"52:54:00:00:00:02"}]}]}`

func TestVMGetResolvesName(t *testing.T) {
	server := twirpServer(t, map[string]string{
		"ListVMs": vmListJSON,
		"GetVM":   `{"virtual_machine":{"id":"vm-1","name":"example"}}`,
	})
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "json", "vm", "get", "EXAMPLE"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "{\"id\":\"vm-1\",\"name\":\"example\"}\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if err := run([]string{"--server", server.URL, "vm", "get", "missing"}, &output); err == nil || !strings.Contains(err.Error(), `"missing"`) {
		t.Errorf("err = %v, want unknown VM error", err)
	}
}

func TestGlobalFlagsAfterCommand(t *testing.T) {
	server := vmListServer(t)
	var output bytes.Buffer
	if err := run([]string{"vm", "list", "--server", server.URL, "-o=json"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "[{\"id\":\"vm-1\",\"name\":\"example\"}]\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestVMAddressWaitsForLease(t *testing.T) {
	addressPollInterval = time.Millisecond
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/twirp/apprunner.v1.AppRunnerService/ListVMs":
			_, _ = response.Write([]byte(vmListJSON))
		case "/twirp/apprunner.v1.AppRunnerService/GetVM":
			calls++
			addresses := `[]`
			if calls >= 2 {
				addresses = `["192.168.100.50"]`
			}
			_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-1","name":"example","nics":[{"id":"n0","mode":"NETWORK_MODE_BRIDGE","bridge_name":"br0","mac_address":"52:54:00:00:00:01","addresses":` + addresses + `}]}}`))
		default:
			t.Errorf("unexpected path %q", request.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "json", "vm", "address", "--wait", "5s", "example"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "[{\"nic_id\":\"n0\",\"bridge_name\":\"br0\",\"mac_address\":\"52:54:00:00:00:01\",\"address\":\"192.168.100.50\"}]\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if calls < 2 {
		t.Errorf("VM polled %d times, want at least 2", calls)
	}
	output.Reset()
	calls = 0
	if err := run([]string{"--server", server.URL, "vm", "address", "example"}, &output); err == nil || !strings.Contains(err.Error(), "no DHCP lease") {
		t.Errorf("err = %v, want missing lease error without --wait", err)
	}
	if err := run([]string{"--server", server.URL, "vm", "address", "nat-vm"}, &output); err == nil || !strings.Contains(err.Error(), "no bridged") {
		t.Errorf("err = %v, want no bridged interface error", err)
	}
}

func TestNetLeases(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var body struct {
			BridgeName string `json:"bridge_name"`
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		response.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(request.URL.Path, "/ListBridgeLeases") || body.BridgeName != "br0" {
			response.WriteHeader(http.StatusNotFound)
			_, _ = response.Write([]byte(`{"code":"not_found","msg":"bridge not found"}`))
			return
		}
		_, _ = response.Write([]byte(`{"leases":[{"hardware_address":"52:54:00:00:00:01","address":"192.168.100.50","vm_name":"example"}]}`))
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "net", "leases", "br0"}, &output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "HARDWARE_ADDRESS   ADDRESS         VM_NAME\n52:54:00:00:00:01  192.168.100.50  example\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if err := run([]string{"--server", server.URL, "net", "leases", "missing"}, &output); err == nil {
		t.Error("expected an error for an unknown bridge")
	}
}

func TestVMCreateFromTemplateAndStart(t *testing.T) {
	var created struct {
		Name              string `json:"name"`
		CloudInitEnabled  bool   `json:"cloud_init_enabled"`
		CloudInitUserData string `json:"cloud_init_user_data"`
		Disks             []struct {
			SizeGib     uint32 `json:"size_gib"`
			SourceImage string `json:"source_image"`
		} `json:"disks"`
		Nics []struct {
			Mode       string `json:"mode"`
			BridgeName string `json:"bridge_name"`
		} `json:"nics"`
	}
	started := false
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/twirp/apprunner.v1.AppRunnerService/ListCloudInitTemplates":
			_, _ = response.Write([]byte(`{"templates":[{"name":"base","user_data":"#cloud-config\nhostname: x\n"}]}`))
		case "/twirp/apprunner.v1.AppRunnerService/CreateVM":
			if err := json.NewDecoder(request.Body).Decode(&created); err != nil {
				t.Error(err)
			}
			_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-9","name":"node","status":"VM_STATUS_STOPPED"}}`))
		case "/twirp/apprunner.v1.AppRunnerService/StartVM":
			started = true
			_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-9","name":"node","status":"VM_STATUS_RUNNING"}}`))
		default:
			t.Errorf("unexpected path %q", request.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "json", "vm", "create", "--name", "node", "--disk", "20:ubuntu.img", "--nic", "bridge:br0", "--cloud-init-template", "base", "--start"}, &output); err != nil {
		t.Fatal(err)
	}
	if created.Name != "node" || !created.CloudInitEnabled || created.CloudInitUserData != "#cloud-config\nhostname: x\n" {
		t.Errorf("create request = %+v", created)
	}
	if len(created.Disks) != 1 || created.Disks[0].SizeGib != 20 || created.Disks[0].SourceImage != "ubuntu.img" {
		t.Errorf("create request disks = %+v", created.Disks)
	}
	if len(created.Nics) != 1 || created.Nics[0].Mode != "NETWORK_MODE_BRIDGE" || created.Nics[0].BridgeName != "br0" {
		t.Errorf("create request nics = %+v", created.Nics)
	}
	if !started {
		t.Error("expected the VM to be started")
	}
	if got, want := output.String(), "{\"id\":\"vm-9\",\"name\":\"node\",\"status\":\"VM_STATUS_RUNNING\"}\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if err := run([]string{"--server", server.URL, "vm", "create", "--name", "node", "--cloud-init-template", "base", "--cloud-init-file", "x"}, &output); err == nil {
		t.Error("expected an error when both cloud-init sources are given")
	}
}

func TestSubcommandFlagsAfterPositionalArguments(t *testing.T) {
	var request struct {
		ID    string `json:"id"`
		Force bool   `json:"force"`
	}
	server := twirpServer(t, map[string]string{"ListVMs": vmListJSON})
	stop := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ListVMs") {
			response.Header().Set("Content-Type", "application/json")
			_, _ = response.Write([]byte(vmListJSON))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-1","name":"example","status":"VM_STATUS_STOPPING"}}`))
	}))
	t.Cleanup(stop.Close)
	server.Close()
	var output bytes.Buffer
	if err := run([]string{"--server", stop.URL, "vm", "stop", "example", "--force"}, &output); err != nil {
		t.Fatal(err)
	}
	if request.ID != "vm-1" || !request.Force {
		t.Errorf("request = %+v, want id vm-1 with force", request)
	}
	if got, want := output.String(), "id      vm-1\nname    example\nstatus  VM_STATUS_STOPPING\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestVMUpdateSendsOnlyGivenFields(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/ListVMs") {
			_, _ = response.Write([]byte(`{"virtual_machines":[{"id":"vm-1","name":"example","description":"lab","cpus":4,"memory_mib":6144}]}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-1","name":"example","cpus":4,"memory_mib":8192}}`))
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "-o", "json", "vm", "update", "example", "--memory", "8192"}, &output); err != nil {
		t.Fatal(err)
	}
	if request["id"] != "vm-1" || request["memory_mib"] != float64(8192) {
		t.Errorf("request = %+v, want id vm-1 with memory 8192", request)
	}
	for _, absent := range []string{"name", "description", "cpus"} {
		if _, present := request[absent]; present {
			t.Errorf("request unexpectedly included %s: %+v", absent, request)
		}
	}
}

func TestNetBridgeConfigureDefaultsServicesOff(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/ConfigureBridge") {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		_, _ = response.Write([]byte(`{"status":{"can_manage":true}}`))
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "net", "bridge", "configure", "br0", "--dhcp", "--cidr", "10.9.0.0/24"}, &output); err != nil {
		t.Fatal(err)
	}
	if request["bridge_name"] != "br0" || request["dhcp_enabled"] != true || request["cidr"] != "10.9.0.0/24" {
		t.Errorf("request = %+v", request)
	}
	for _, off := range []string{"nat_enabled", "dns_enabled", "auto_dns"} {
		if value, present := request[off]; present && value != false {
			t.Errorf("%s defaulted on: %+v", off, request)
		}
	}
}

func TestNetBridgeConfigureGatewayOnly(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		_, _ = response.Write([]byte(`{"status":{"can_manage":true}}`))
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "net", "bridge", "configure", "prov0", "--gateway-only", "--cidr", "172.22.0.0/24", "--nat"}, &output); err != nil {
		t.Fatal(err)
	}
	if request["bridge_name"] != "prov0" || request["gateway_only"] != true || request["cidr"] != "172.22.0.0/24" || request["nat_enabled"] != true {
		t.Errorf("request = %+v", request)
	}
	if value, present := request["dhcp_enabled"]; present && value != false {
		t.Errorf("gateway-only request enabled DHCP: %+v", request)
	}
	request = nil
	for _, args := range [][]string{
		{"net", "bridge", "configure", "prov0", "--gateway-only"},
		{"net", "bridge", "configure", "prov0", "--gateway-only", "--dhcp", "--cidr", "172.22.0.0/24"},
	} {
		if err := run(append([]string{"--server", server.URL}, args...), &output); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if request != nil {
		t.Errorf("an invalid gateway-only command reached the server: %+v", request)
	}
}

func TestVMStopForceAfterIsNotTheRequestTimeout(t *testing.T) {
	var request struct {
		ID             string `json:"id"`
		Force          bool   `json:"force"`
		TimeoutSeconds uint32 `json:"timeout_seconds"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/ListVMs") {
			_, _ = response.Write([]byte(vmListJSON))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		_, _ = response.Write([]byte(`{"virtual_machine":{"id":"vm-1","name":"example","status":"VM_STATUS_STOPPING"}}`))
	}))
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := run([]string{"--server", server.URL, "vm", "stop", "example", "--force-after", "90s"}, &output); err != nil {
		t.Fatal(err)
	}
	if request.ID != "vm-1" || request.Force || request.TimeoutSeconds != 90 {
		t.Errorf("request = %+v, want a graceful stop escalating after 90s", request)
	}
}

func TestDiskSpecParsesBusAndSerial(t *testing.T) {
	spec, err := diskSpec("960,nvme,serial=LAB-OS-0001")
	if err != nil || spec.GetSizeGib() != 960 || spec.GetBus() != apprunnerv1.DiskBus_DISK_BUS_NVME || spec.GetSerial() != "LAB-OS-0001" || spec.GetSourceImage() != "" {
		t.Fatalf("diskSpec = %v, %v", spec, err)
	}
	spec, err = diskSpec("40:ubuntu.img,virtio")
	if err != nil || spec.GetSourceImage() != "ubuntu.img" || spec.GetBus() != apprunnerv1.DiskBus_DISK_BUS_VIRTIO {
		t.Fatalf("diskSpec = %v, %v", spec, err)
	}
	for _, value := range []string{"20,scsi", "x,nvme", "0"} {
		if _, err := diskSpec(value); err == nil {
			t.Errorf("diskSpec(%q) should fail", value)
		}
	}
}

func TestCDROMMediaRecognisesURLs(t *testing.T) {
	for value, want := range map[string][2]string{
		"installer.iso":               {"installer.iso", ""},
		"":                            {"", ""},
		"http://10.0.0.5/a.iso":       {"", "http://10.0.0.5/a.iso"},
		"HTTPS://media.example/a.iso": {"", "HTTPS://media.example/a.iso"},
	} {
		if iso, url := cdromMedia(value); iso != want[0] || url != want[1] {
			t.Errorf("cdromMedia(%q) = %q, %q", value, iso, url)
		}
	}
}
