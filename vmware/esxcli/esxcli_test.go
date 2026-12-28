package esxcli

import (
	"strings"
	"testing"
)

func TestSOAPResponseErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		response *ExecuteSoapResponse
		want     string
	}{
		"no response":     {nil, "no return value"},
		"no return value": {&ExecuteSoapResponse{}, "no return value"},
		"fault": {&ExecuteSoapResponse{Returnval: &ReflectManagedMethodExecuterSoapResult{
			Fault: &ReflectManagedMethodExecuterSoapFault{FaultMsg: "unknown nic"},
		}}, "unknown nic"},
	} {
		if _, err := soapResponse(tc.response); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to contain %q", name, err, tc.want)
		}
	}
}
