package main

import (
	"os"
	"path/filepath"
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

func TestGetOperatorNamespace(t *testing.T) {
	dir := t.TempDir()

	ns, err := getOperatorNamespace(filepath.Join(dir, "missing"))
	if err != nil || ns != "" {
		t.Fatalf("missing file: got %q, %v; want empty, nil", ns, err)
	}

	path := filepath.Join(dir, "namespace")
	if err := os.WriteFile(path, []byte("openstack\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ns, err = getOperatorNamespace(path)
	if err != nil || ns != "openstack" {
		t.Fatalf("got %q, %v; want \"openstack\", nil", ns, err)
	}
}

func TestValidateOperatorNamespace(t *testing.T) {
	watched := []string{"openstack", "openshift-machine-api", "openshift-sriov-network-operator"}
	if err := validateOperatorNamespace("openstack", watched); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := validateOperatorNamespace("osp-operators", watched); err == nil {
		t.Fatal("expected error for an operator namespace that is not watched")
	}
}
