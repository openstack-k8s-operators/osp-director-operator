package main

import (
	"reflect"
	"testing"
)

func TestParseWatchNamespaces(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    []string
		wantErr bool
	}{
		{name: "single", value: "openstack", want: []string{"openstack"}},
		{
			name:  "default list",
			value: "openstack,openshift-machine-api,openshift-sriov-network-operator",
			want:  []string{"openstack", "openshift-machine-api", "openshift-sriov-network-operator"},
		},
		{name: "whitespace and empty entries", value: " openstack , ,openshift-machine-api,", want: []string{"openstack", "openshift-machine-api"}},
		{name: "duplicates", value: "openstack,openstack", want: []string{"openstack"}},
		{name: "empty", value: "", wantErr: true},
		{name: "only separators", value: " , ,", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWatchNamespaces(tt.value)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
