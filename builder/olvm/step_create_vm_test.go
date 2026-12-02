package olvm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/packer-plugin-sdk/packer"
)

// go-ovirt v4.3.4 dropped every network listed after one with <name_servers>.
const networksWithDNSResolverXML = `<networks>
  <network href="/ovirt-engine/api/networks/mgmt-id" id="mgmt-id">
    <name>ovirtmgmt</name>
    <dns_resolver_configuration>
      <name_servers>
        <name_server>203.0.113.53</name_server>
        <name_server>203.0.113.54</name_server>
      </name_servers>
    </dns_resolver_configuration>
    <usages><usage>vm</usage><usage>management</usage></usages>
  </network>
  <network href="/ovirt-engine/api/networks/storage-id" id="storage-id">
    <name>storage</name>
    <usages><usage>vm</usage></usages>
  </network>
  <network href="/ovirt-engine/api/networks/build-id" id="build-id">
    <name>build-net</name>
    <usages><usage>vm</usage></usages>
  </network>
</networks>`

const vnicProfilesXML = `<vnic_profiles>
  <vnic_profile href="/ovirt-engine/api/vnicprofiles/mgmt-profile-id" id="mgmt-profile-id">
    <name>ovirtmgmt</name>
    <network href="/ovirt-engine/api/networks/mgmt-id" id="mgmt-id"/>
  </vnic_profile>
  <vnic_profile href="/ovirt-engine/api/vnicprofiles/build-profile-id" id="build-profile-id">
    <name>build-net</name>
    <network href="/ovirt-engine/api/networks/build-id" id="build-id"/>
  </vnic_profile>
</vnic_profiles>`

func TestManageNetworkInterfacesAfterNetworkWithDNSNameServers(t *testing.T) {
	var addedNic string

	mux := http.NewServeMux()
	mux.HandleFunc("/ovirt-engine/sso/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"test-token","token_type":"bearer"}`)
	})
	mux.HandleFunc("/ovirt-engine/api", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<api></api>`)
	})
	mux.HandleFunc("/ovirt-engine/api/networks", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, networksWithDNSResolverXML)
	})
	mux.HandleFunc("/ovirt-engine/api/clusters/cluster-id/networks", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, networksWithDNSResolverXML)
	})
	mux.HandleFunc("/ovirt-engine/api/vnicprofiles", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, vnicProfilesXML)
	})
	mux.HandleFunc("/ovirt-engine/api/vms/vm-id/nics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			addedNic = string(body)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `<nic href="/ovirt-engine/api/vms/vm-id/nics/nic-id" id="nic-id"><name>nic1</name></nic>`)
			return
		}
		io.WriteString(w, `<nics></nics>`)
	})

	server := httptest.NewTLSServer(mux)
	defer server.Close()

	apiURL, err := url.Parse(server.URL + "/ovirt-engine/api")
	if err != nil {
		t.Fatal(err)
	}

	config := &Config{
		AccessConfig: AccessConfig{
			olvmParsedURL: apiURL,
			TLSInsecure:   true,
			Username:      "user@internal",
			Password:      "secret",
		},
		NetworkName: "build-net",
		MaxRetries:  1,
	}

	connWrapper, err := NewConnectionWrapper(config, packer.TestUi(t))
	if err != nil {
		t.Fatalf("creating connection: %s", err)
	}
	defer connWrapper.Close()

	step := &stepCreateVM{}
	if err := step.manageNetworkInterfaces(connWrapper, config, "vm-id", "cluster-id"); err != nil {
		t.Fatalf("manageNetworkInterfaces: %s", err)
	}

	if !strings.Contains(addedNic, `id="build-id"`) {
		t.Errorf("NIC was not attached to network build-net; request body: %s", addedNic)
	}
	if !strings.Contains(addedNic, `id="build-profile-id"`) {
		t.Errorf("NIC was not attached to vNIC profile build-net; request body: %s", addedNic)
	}
}
